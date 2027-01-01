-- +goose Up
-- How often each signed-in page and MCP tool is used: counters only, by route
-- pattern or tool name. See github.com/drkgrntt/appkit/usage.
CREATE TABLE usage_counts (
    org_id uuid NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    user_id uuid REFERENCES users (id) ON DELETE CASCADE, -- null: a token with no known maker
    day date NOT NULL,
    kind text NOT NULL CHECK (kind IN ('page', 'tool')),
    name text NOT NULL CHECK (length(name) <= 200),
    count bigint NOT NULL,
    UNIQUE NULLS NOT DISTINCT (org_id, day, user_id, kind, name)
);

-- +goose Down
DROP TABLE usage_counts;
