-- +goose Up
-- A token records who made it, so removing that person from the org can revoke
-- what they made. Tokens that exist now stay NULL: their maker is unknown, and a
-- removal does not touch them. If the account is ever deleted the token stays
-- and the maker becomes unknown.
ALTER TABLE api_tokens ADD COLUMN created_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX api_tokens_created_by_idx ON api_tokens (org_id, created_by_user_id) WHERE created_by_user_id IS NOT NULL;

-- +goose Down
DROP INDEX api_tokens_created_by_idx;
ALTER TABLE api_tokens DROP COLUMN created_by_user_id;
