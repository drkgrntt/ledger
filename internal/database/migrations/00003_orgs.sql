-- +goose Up
-- Step 1 of 4 for multi-tenancy. Additive only: old code keeps working against
-- this schema, because every new column is nullable.
CREATE TABLE orgs (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name       text NOT NULL CHECK (name <> ''),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER orgs_set_updated_at BEFORE UPDATE ON orgs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE memberships (
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    org_id     uuid NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    role       text NOT NULL CHECK (role IN ('owner', 'member')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, org_id)
);
CREATE INDEX memberships_org_id_idx ON memberships (org_id);

ALTER TABLE clients           ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE projects          ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE invoices          ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE invoice_lines     ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE time_entries      ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE payments          ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE categories        ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE vendors           ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE recurring_rules   ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE expenses          ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE receipts          ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE recurring_runs    ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE trips             ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE mileage_rates     ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE other_income      ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE business_settings ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
ALTER TABLE api_tokens        ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE RESTRICT;
-- A session's org is the one the person is working in; it goes with the org.
ALTER TABLE sessions          ADD COLUMN org_id uuid REFERENCES orgs (id) ON DELETE CASCADE;

-- The running timer is per person, so a time entry says whose it is.
ALTER TABLE time_entries ADD COLUMN user_id uuid REFERENCES users (id) ON DELETE RESTRICT;

-- +goose Down
ALTER TABLE time_entries DROP COLUMN user_id;
ALTER TABLE sessions          DROP COLUMN org_id;
ALTER TABLE api_tokens        DROP COLUMN org_id;
ALTER TABLE business_settings DROP COLUMN org_id;
ALTER TABLE other_income      DROP COLUMN org_id;
ALTER TABLE mileage_rates     DROP COLUMN org_id;
ALTER TABLE trips             DROP COLUMN org_id;
ALTER TABLE recurring_runs    DROP COLUMN org_id;
ALTER TABLE receipts          DROP COLUMN org_id;
ALTER TABLE expenses          DROP COLUMN org_id;
ALTER TABLE recurring_rules   DROP COLUMN org_id;
ALTER TABLE vendors           DROP COLUMN org_id;
ALTER TABLE categories        DROP COLUMN org_id;
ALTER TABLE payments          DROP COLUMN org_id;
ALTER TABLE time_entries      DROP COLUMN org_id;
ALTER TABLE invoice_lines     DROP COLUMN org_id;
ALTER TABLE invoices          DROP COLUMN org_id;
ALTER TABLE projects          DROP COLUMN org_id;
ALTER TABLE clients           DROP COLUMN org_id;
DROP TABLE memberships, orgs;
