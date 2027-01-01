-- +goose Up
-- The forgot password and change email links. Only a hash of a link's token is
-- kept. See github.com/drkgrntt/appkit/account.
ALTER TABLE users
    ADD COLUMN reset_token_hash text,
    ADD COLUMN reset_expires_at timestamptz,
    ADD COLUMN new_email text,
    ADD COLUMN email_token_hash text,
    ADD COLUMN email_expires_at timestamptz;
CREATE UNIQUE INDEX users_reset_token_hash_key ON users (reset_token_hash);
CREATE UNIQUE INDEX users_email_token_hash_key ON users (email_token_hash);

-- No link outlives a change of password or email, however the change is made.
-- +goose StatementBegin
CREATE FUNCTION users_drop_account_links() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.reset_token_hash := NULL;
    NEW.reset_expires_at := NULL;
    NEW.new_email := NULL;
    NEW.email_token_hash := NULL;
    NEW.email_expires_at := NULL;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER users_drop_account_links BEFORE UPDATE OF password_hash, email ON users
    FOR EACH ROW WHEN (OLD.password_hash IS DISTINCT FROM NEW.password_hash OR OLD.email IS DISTINCT FROM NEW.email)
    EXECUTE FUNCTION users_drop_account_links();

-- +goose Down
DROP TRIGGER users_drop_account_links ON users;
DROP FUNCTION users_drop_account_links();
ALTER TABLE users
    DROP COLUMN reset_token_hash,
    DROP COLUMN reset_expires_at,
    DROP COLUMN new_email,
    DROP COLUMN email_token_hash,
    DROP COLUMN email_expires_at;
