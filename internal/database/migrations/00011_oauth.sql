-- +goose Up
-- Signing in from an MCP connector (Claude, ChatGPT). See
-- github.com/drkgrntt/appkit/oauth.
CREATE TABLE oauth_clients (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    redirect_uris jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
-- Registration is public: it prunes by age and reuses by name.
CREATE INDEX oauth_clients_created_at_idx ON oauth_clients (created_at);
CREATE INDEX oauth_clients_name_idx ON oauth_clients (name);

-- One person's "Allow", for one org. It goes with the membership.
CREATE TABLE oauth_grants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    org_id uuid NOT NULL,
    client_id uuid NOT NULL REFERENCES oauth_clients (id) ON DELETE CASCADE,
    client_name text NOT NULL,
    redirect_host text NOT NULL,
    can_write boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at timestamptz,
    FOREIGN KEY (user_id, org_id) REFERENCES memberships (user_id, org_id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX oauth_grants_org_id_key ON oauth_grants (org_id, id);
CREATE INDEX oauth_grants_org_created_idx ON oauth_grants (org_id, created_at);
CREATE INDEX oauth_grants_user_id_idx ON oauth_grants (user_id);
CREATE INDEX oauth_grants_client_id_idx ON oauth_grants (client_id);

-- Codes, access tokens and refresh tokens. Only a hash of each is kept.
CREATE TABLE oauth_tokens (
    token_hash text PRIMARY KEY,
    grant_id uuid NOT NULL,
    user_id uuid NOT NULL,
    org_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('code', 'access', 'refresh')),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    retried_at timestamptz, -- the one retry a spent refresh token gets
    created_at timestamptz NOT NULL DEFAULT now(),
    redirect_uri text NOT NULL DEFAULT '',
    code_challenge text NOT NULL DEFAULT '',
    FOREIGN KEY (org_id, grant_id) REFERENCES oauth_grants (org_id, id) ON DELETE CASCADE
);
CREATE INDEX oauth_tokens_grant_id_idx ON oauth_tokens (grant_id);

-- Stopping being an owner ends that org's connections, and being made one again
-- does not bring them back.
-- +goose StatementBegin
CREATE FUNCTION memberships_end_oauth() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.role = 'owner' AND NEW.role <> 'owner' THEN
        UPDATE oauth_grants SET revoked_at = now()
        WHERE org_id = OLD.org_id AND user_id = OLD.user_id AND revoked_at IS NULL;
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER memberships_end_oauth AFTER UPDATE OF role ON memberships
    FOR EACH ROW EXECUTE FUNCTION memberships_end_oauth();

-- A new password, however it was set, ends every connection of that user.
-- +goose StatementBegin
CREATE FUNCTION users_end_oauth() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE oauth_grants SET revoked_at = now() WHERE user_id = NEW.id AND revoked_at IS NULL;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER users_end_oauth AFTER UPDATE OF password_hash ON users
    FOR EACH ROW WHEN (OLD.password_hash IS DISTINCT FROM NEW.password_hash)
    EXECUTE FUNCTION users_end_oauth();

-- +goose Down
DROP TRIGGER users_end_oauth ON users;
DROP FUNCTION users_end_oauth();
DROP TRIGGER memberships_end_oauth ON memberships;
DROP FUNCTION memberships_end_oauth();
DROP TABLE oauth_tokens, oauth_grants, oauth_clients;
