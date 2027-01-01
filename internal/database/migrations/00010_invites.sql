-- +goose Up
-- Inviting members by email. See github.com/drkgrntt/appkit/invite.
-- member_limit is the most people an org's owner can invite it up to, pending
-- invites included. The operator raises it for one org.
ALTER TABLE orgs ADD COLUMN member_limit integer NOT NULL DEFAULT 5 CHECK (member_limit >= 0);

-- Only a hash of a link's token is kept.
CREATE TABLE invites (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    email text NOT NULL,
    token_hash text NOT NULL,
    invited_by_user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX invites_org_email_key ON invites (org_id, lower(email));
CREATE UNIQUE INDEX invites_token_hash_key ON invites (token_hash);

-- Someone who joins an org another way, such as by command, needs no invite,
-- and an old link must not let them back in after they are removed.
-- +goose StatementBegin
CREATE FUNCTION memberships_drop_invite() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM invites WHERE org_id = NEW.org_id
        AND lower(email) = (SELECT lower(email) FROM users WHERE id = NEW.user_id);
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER memberships_drop_invite AFTER INSERT ON memberships
    FOR EACH ROW EXECUTE FUNCTION memberships_drop_invite();

-- Leaving an org, or stopping being its owner, takes invites with it: those
-- addressed to someone who was removed, so none lets them back in, and those an
-- owner sent, so they stop counting against member_limit.
-- +goose StatementBegin
CREATE FUNCTION memberships_end_invites() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM invites WHERE org_id = OLD.org_id
            AND (invited_by_user_id = OLD.user_id
                OR lower(email) = (SELECT lower(email) FROM users WHERE id = OLD.user_id));
    ELSIF OLD.role = 'owner' AND NEW.role <> 'owner' THEN
        DELETE FROM invites WHERE org_id = OLD.org_id AND invited_by_user_id = OLD.user_id;
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER memberships_end_invites AFTER DELETE OR UPDATE OF role ON memberships
    FOR EACH ROW EXECUTE FUNCTION memberships_end_invites();

-- +goose Down
DROP TRIGGER memberships_end_invites ON memberships;
DROP FUNCTION memberships_end_invites();
DROP TRIGGER memberships_drop_invite ON memberships;
DROP FUNCTION memberships_drop_invite();
DROP TABLE invites;
ALTER TABLE orgs DROP COLUMN member_limit;
