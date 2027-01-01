package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"ledger/internal/apperr"
	"ledger/internal/demo"
)

// Roles. An owner may change org settings, API tokens and members; a member has
// the same access to the org's records.
const (
	RoleOwner  = "owner"
	RoleMember = "member"
)

// ErrNotMember means the user has no membership in the org. It is reported as
// not found, so an org id the user cannot use looks like one that does not exist.
var ErrNotMember = errors.New("that account is not a member of that org")

// DemoOrgNameMessage is why the demo org keeps its name.
const DemoOrgNameMessage = "This is the demo account, so the org can't be renamed."

// Org is an org a user belongs to.
type Org struct {
	ID   uuid.UUID
	Name string
	Role string
}

// orgName trims and checks a name, for a new org and a rename alike.
func orgName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", apperr.Invalid("An org name is 1 to 100 characters.")
	}
	return name, nil
}

// CreateOrg makes an org with its default business profile and no people.
func (s *Service) CreateOrg(ctx context.Context, name string) (uuid.UUID, error) {
	name, err := orgName(name)
	if err != nil {
		return uuid.Nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return uuid.Nil, fmt.Errorf("create org: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var id uuid.UUID
	if err := tx.QueryRowContext(ctx, `INSERT INTO orgs (name) VALUES ($1) RETURNING id`, name).Scan(&id); err != nil {
		return uuid.Nil, fmt.Errorf("create org: %w", err)
	}
	// The app expects one business profile per org; the defaults fill it.
	if _, err := tx.ExecContext(ctx, `INSERT INTO business_settings (org_id) VALUES ($1)`, id); err != nil {
		return uuid.Nil, fmt.Errorf("create org settings: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, fmt.Errorf("create org: %w", err)
	}
	return id, nil
}

// RenameOrg changes the org's name, at the request of actor (an owner). The
// demo login is shared, so its org keeps its name. The business name on
// invoices is a separate setting and is not touched.
func (s *Service) RenameOrg(ctx context.Context, actor, orgID uuid.UUID, name string) error {
	if orgID == demo.OrgID {
		return apperr.Invalid(DemoOrgNameMessage)
	}
	name, err := orgName(name)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("rename org: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	owners, err := lockOwners(ctx, tx, orgID)
	if err != nil {
		return err
	}
	if !owners[actor] {
		return ErrNotOwner
	}
	if _, err := tx.ExecContext(ctx, `UPDATE orgs SET name = $2 WHERE id = $1`, orgID, name); err != nil {
		return fmt.Errorf("rename org: %w", err)
	}
	return tx.Commit()
}

// AddMember puts a user in an org with a role, or changes the role they have.
func (s *Service) AddMember(ctx context.Context, userID, orgID uuid.UUID, role string) error {
	if role != RoleOwner && role != RoleMember {
		return apperr.Invalid("A role is owner or member.")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("add member: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if role == RoleMember {
		// An org keeps at least one owner: without one, API tokens (which act as
		// the oldest owner) and imports stop working. Lock the owners so two
		// demotions cannot both pass.
		rows, err := tx.QueryContext(ctx, `SELECT user_id FROM memberships WHERE org_id = $1 AND role = 'owner' FOR UPDATE`, orgID)
		if err != nil {
			return fmt.Errorf("add member: %w", err)
		}
		var owners []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			owners = append(owners, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(owners) == 1 && owners[0] == userID {
			return apperr.Invalid("An org needs at least one owner. Make someone else an owner first.")
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, org_id) DO UPDATE SET role = EXCLUDED.role`, userID, orgID, role)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return apperr.Invalid("That user or org does not exist.")
	}
	if err != nil {
		return fmt.Errorf("add member: %w", err)
	}
	return tx.Commit()
}

// UserByEmail finds an account's id.
func (s *Service) UserByEmail(ctx context.Context, email string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE lower(email) = lower($1)`,
		strings.TrimSpace(email)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, ErrNoUser
	}
	return id, err
}

// OrgsOf lists the orgs a user belongs to, oldest membership first. The first
// is where a new login starts.
func (s *Service) OrgsOf(ctx context.Context, userID uuid.UUID) ([]Org, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT o.id, o.name, m.role FROM memberships m JOIN orgs o ON o.id = m.org_id
		WHERE m.user_id = $1 ORDER BY m.created_at, o.name, o.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list orgs: %w", err)
	}
	defer rows.Close()
	var out []Org
	for rows.Next() {
		var o Org
		if err := rows.Scan(&o.ID, &o.Name, &o.Role); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// RoleIn is the user's role in an org, or ErrNotMember.
func (s *Service) RoleIn(ctx context.Context, userID, orgID uuid.UUID) (string, error) {
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT role FROM memberships WHERE user_id = $1 AND org_id = $2`, userID, orgID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotMember
	}
	return role, err
}

// SwitchOrg points a session at another org the session's user belongs to.
func (s *Service) SwitchOrg(ctx context.Context, sessionID, userID, orgID uuid.UUID) error {
	return sessions.Switch(ctx, s.db, sessionID, userID, orgID)
}

// OldestOwner is the org's longest-standing owner. An API token whose maker is
// unknown or gone acts as them where a record needs a person (logged time).
func (s *Service) OldestOwner(ctx context.Context, orgID uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.QueryRowContext(ctx, `
		SELECT user_id FROM memberships WHERE org_id = $1 AND role = 'owner'
		ORDER BY created_at, user_id LIMIT 1`, orgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, ErrNotMember
	}
	return id, err
}

// OrgIDs lists every org, for jobs that work inside each one in turn.
func (s *Service) OrgIDs(ctx context.Context) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.eachOrg(ctx, func(org uuid.UUID) error {
		out = append(out, org)
		return nil
	})
	return out, err
}

// eachOrg runs fn once per org. Work that spans orgs goes through here, so each
// statement still names one org (tenancy rule 9).
func (s *Service) eachOrg(ctx context.Context, fn func(org uuid.UUID) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM orgs ORDER BY created_at, id`)
	if err != nil {
		return err
	}
	var orgs []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		orgs = append(orgs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, org := range orgs {
		if err := fn(org); err != nil {
			return err
		}
	}
	return nil
}
