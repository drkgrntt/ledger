-- +goose Up
-- Step 2 of 4: put everything that exists today into one org, make every
-- existing user an owner of it, and give every time entry to the oldest user
-- (there was one account, so it was always theirs).
--
-- A database with no users and no data (a new install, a test) gets no org;
-- createorg makes one, with its business profile. The default profile row that
-- 00001 inserted belongs to no org, so it goes.
-- +goose StatementBegin
DO $$
DECLARE
    first_org  uuid;
    first_user uuid;
BEGIN
    IF EXISTS (SELECT 1 FROM users)
       OR EXISTS (SELECT 1 FROM clients)
       OR EXISTS (SELECT 1 FROM invoices)
       OR EXISTS (SELECT 1 FROM expenses)
       OR EXISTS (SELECT 1 FROM trips)
       OR EXISTS (SELECT 1 FROM time_entries)
       OR EXISTS (SELECT 1 FROM other_income)
       OR EXISTS (SELECT 1 FROM api_tokens)
       OR EXISTS (SELECT 1 FROM projects)
       OR EXISTS (SELECT 1 FROM invoice_lines)
       OR EXISTS (SELECT 1 FROM payments)
       OR EXISTS (SELECT 1 FROM categories)
       OR EXISTS (SELECT 1 FROM vendors)
       OR EXISTS (SELECT 1 FROM recurring_rules)
       OR EXISTS (SELECT 1 FROM receipts)
       OR EXISTS (SELECT 1 FROM recurring_runs)
       OR EXISTS (SELECT 1 FROM mileage_rates)
       OR EXISTS (SELECT 1 FROM sessions) THEN
        SELECT id INTO first_user FROM users ORDER BY created_at, id LIMIT 1;
        IF first_user IS NULL AND EXISTS (SELECT 1 FROM time_entries) THEN
            RAISE EXCEPTION 'time entries exist but there is no user to own them';
        END IF;

        INSERT INTO orgs (name) VALUES ('Personal') RETURNING id INTO first_org;
        INSERT INTO memberships (user_id, org_id, role)
            SELECT id, first_org, 'owner' FROM users;

        UPDATE clients           SET org_id = first_org;
        UPDATE projects          SET org_id = first_org;
        UPDATE invoices          SET org_id = first_org;
        UPDATE invoice_lines     SET org_id = first_org;
        UPDATE time_entries      SET org_id = first_org, user_id = first_user;
        UPDATE payments          SET org_id = first_org;
        UPDATE categories        SET org_id = first_org;
        UPDATE vendors           SET org_id = first_org;
        UPDATE recurring_rules   SET org_id = first_org;
        UPDATE expenses          SET org_id = first_org;
        UPDATE receipts          SET org_id = first_org;
        UPDATE recurring_runs    SET org_id = first_org;
        UPDATE trips             SET org_id = first_org;
        UPDATE mileage_rates     SET org_id = first_org;
        UPDATE other_income      SET org_id = first_org;
        UPDATE business_settings SET org_id = first_org;
        UPDATE api_tokens        SET org_id = first_org;
        UPDATE sessions          SET org_id = first_org;
    ELSE
        DELETE FROM business_settings;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- Undoing the backfill is dropping the columns in 00003, which goes with this
-- step. The empty-database case deleted the default profile row; put it back so
-- 00001's single row exists again.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM business_settings) THEN
        INSERT INTO business_settings DEFAULT VALUES;
    END IF;
END $$;
-- +goose StatementEnd
