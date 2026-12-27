package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
)

// ErrNotOwner means the person asking to manage members is not an owner of the
// org (any more). The route gate normally stops this first.
var ErrNotOwner = errors.New("only an owner can manage members")

// Member is one person in an org.
type Member struct {
	UserID   uuid.UUID
	Email    string
	Role     string
	JoinedAt time.Time
}

// maxMembers bounds the list; an org is a handful of people.
const maxMembers = 500

// Members lists an org's people, owners first, then by join date.
func (s *Service) Members(ctx context.Context, orgID uuid.UUID) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.email, m.role, m.created_at
		FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1
		ORDER BY m.role <> 'owner', m.created_at, u.email LIMIT $2`, orgID, maxMembers)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.UserID, &m.Email, &m.Role, &m.JoinedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ChangeMemberRole sets another person's role in the org. actor is the owner
// asking; they cannot change themselves here (the command line can).
func (s *Service) ChangeMemberRole(ctx context.Context, actor, orgID, target uuid.UUID, role string) error {
	if role != RoleOwner && role != RoleMember {
		return apperr.Invalid("A role is owner or member.")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("change role: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err := guardMemberChange(ctx, tx, actor, orgID, target); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE memberships SET role = $3 WHERE user_id = $1 AND org_id = $2`, target, orgID, role); err != nil {
		return fmt.Errorf("change role: %w", err)
	}
	return tx.Commit()
}

// RemoveMember takes a person out of the org. Their sessions working in it move
// to another org they belong to, or end if there is none, so the removal holds
// on their next request. Their API tokens are not theirs: tokens belong to the
// org and do not record who made them, so none are revoked here.
func (s *Service) RemoveMember(ctx context.Context, actor, orgID, target uuid.UUID) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("remove member: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err := guardMemberChange(ctx, tx, actor, orgID, target); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM memberships WHERE user_id = $1 AND org_id = $2`, target, orgID); err != nil {
		return fmt.Errorf("remove member: %w", err)
	}
	// Move sessions to the person's oldest remaining org, if they have one...
	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions SET org_id = (
			SELECT m.org_id FROM memberships m WHERE m.user_id = $1
			ORDER BY m.created_at, m.org_id LIMIT 1), updated_at = now()
		WHERE user_id = $1 AND org_id = $2
		  AND EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = $1)`, target, orgID); err != nil {
		return fmt.Errorf("remove member: %w", err)
	}
	// ...and end any that are left in the org (the person has no other).
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = $1 AND org_id = $2`, target, orgID); err != nil {
		return fmt.Errorf("remove member: %w", err)
	}
	return tx.Commit()
}

// guardMemberChange locks the org's owners, then checks the rules for a change
// to target: the actor is still an owner, the target is in this org (else not
// found), and the target is not the actor.
func guardMemberChange(ctx context.Context, tx *sql.Tx, actor, orgID, target uuid.UUID) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT user_id FROM memberships WHERE org_id = $1 AND role = 'owner' FOR UPDATE`, orgID)
	if err != nil {
		return fmt.Errorf("lock owners: %w", err)
	}
	owners := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		owners[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !owners[actor] {
		return ErrNotOwner
	}
	var one int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM memberships WHERE user_id = $1 AND org_id = $2`, target, orgID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("find member: %w", err)
	}
	if target == actor {
		return apperr.Invalid("You can't change or remove yourself here. Ask another owner, or use the command line.")
	}
	// The last owner cannot be removed or demoted: the actor must be an owner
	// and is not the target, so while the target is an owner there are two.
	return nil
}
