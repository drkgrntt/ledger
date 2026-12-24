-- +goose Up
-- Step 3 of 4: every owned row has an org, and what used to be unique across
-- the database is now unique within an org.
ALTER TABLE clients           ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE projects          ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE invoices          ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE invoice_lines     ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE time_entries      ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE time_entries      ALTER COLUMN user_id SET NOT NULL;
ALTER TABLE payments          ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE categories        ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE vendors           ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE recurring_rules   ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE expenses          ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE receipts          ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE recurring_runs    ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE trips             ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE mileage_rates     ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE other_income      ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE business_settings ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE api_tokens        ALTER COLUMN org_id SET NOT NULL;
ALTER TABLE sessions          ALTER COLUMN org_id SET NOT NULL;

-- One business profile per org. The constant "singleton" column only existed
-- to allow one row.
ALTER TABLE business_settings DROP COLUMN singleton;
ALTER TABLE business_settings ADD CONSTRAINT business_settings_org_id_key UNIQUE (org_id);

ALTER TABLE invoices DROP CONSTRAINT invoices_number_key;
ALTER TABLE invoices ADD CONSTRAINT invoices_org_id_number_key UNIQUE (org_id, number);
ALTER TABLE mileage_rates DROP CONSTRAINT mileage_rates_effective_from_key;
ALTER TABLE mileage_rates ADD CONSTRAINT mileage_rates_org_id_effective_from_key UNIQUE (org_id, effective_from);
ALTER TABLE recurring_runs DROP CONSTRAINT recurring_runs_rule_id_occurs_on_key;
ALTER TABLE recurring_runs ADD CONSTRAINT recurring_runs_org_id_rule_id_occurs_on_key UNIQUE (org_id, rule_id, occurs_on);

-- Imported ids are unique within an org.
ALTER TABLE clients         DROP CONSTRAINT clients_source_external_id_key;
ALTER TABLE projects        DROP CONSTRAINT projects_source_external_id_key;
ALTER TABLE invoices        DROP CONSTRAINT invoices_source_external_id_key;
ALTER TABLE time_entries    DROP CONSTRAINT time_entries_source_external_id_key;
ALTER TABLE payments        DROP CONSTRAINT payments_source_external_id_key;
ALTER TABLE categories      DROP CONSTRAINT categories_source_external_id_key;
ALTER TABLE vendors         DROP CONSTRAINT vendors_source_external_id_key;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_source_external_id_key;
ALTER TABLE expenses        DROP CONSTRAINT expenses_source_external_id_key;
ALTER TABLE receipts        DROP CONSTRAINT receipts_source_external_id_key;
ALTER TABLE trips           DROP CONSTRAINT trips_source_external_id_key;
ALTER TABLE other_income    DROP CONSTRAINT other_income_source_external_id_key;
ALTER TABLE clients         ADD CONSTRAINT clients_org_source_external_id_key         UNIQUE (org_id, source, external_id);
ALTER TABLE projects        ADD CONSTRAINT projects_org_source_external_id_key        UNIQUE (org_id, source, external_id);
ALTER TABLE invoices        ADD CONSTRAINT invoices_org_source_external_id_key        UNIQUE (org_id, source, external_id);
ALTER TABLE time_entries    ADD CONSTRAINT time_entries_org_source_external_id_key    UNIQUE (org_id, source, external_id);
ALTER TABLE payments        ADD CONSTRAINT payments_org_source_external_id_key        UNIQUE (org_id, source, external_id);
ALTER TABLE categories      ADD CONSTRAINT categories_org_source_external_id_key      UNIQUE (org_id, source, external_id);
ALTER TABLE vendors         ADD CONSTRAINT vendors_org_source_external_id_key         UNIQUE (org_id, source, external_id);
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_org_source_external_id_key UNIQUE (org_id, source, external_id);
ALTER TABLE expenses        ADD CONSTRAINT expenses_org_source_external_id_key        UNIQUE (org_id, source, external_id);
ALTER TABLE receipts        ADD CONSTRAINT receipts_org_source_external_id_key        UNIQUE (org_id, source, external_id);
ALTER TABLE trips           ADD CONSTRAINT trips_org_source_external_id_key           UNIQUE (org_id, source, external_id);
ALTER TABLE other_income    ADD CONSTRAINT other_income_org_source_external_id_key    UNIQUE (org_id, source, external_id);

-- One running timer per person per org.
DROP INDEX time_entries_one_running;
CREATE UNIQUE INDEX time_entries_one_running ON time_entries (org_id, user_id) WHERE started_at IS NOT NULL;

-- Queries always filter by org, so the date indexes lead with it. The unique
-- indexes above already lead with org_id for the tables not listed here.
DROP INDEX invoices_issued_on_idx;
DROP INDEX time_entries_work_date_idx;
DROP INDEX payments_paid_on_idx;
DROP INDEX expenses_spent_on_idx;
DROP INDEX trips_driven_on_idx;
DROP INDEX other_income_received_on_idx;
CREATE INDEX invoices_org_issued_on_idx     ON invoices (org_id, issued_on);
CREATE INDEX time_entries_org_work_date_idx ON time_entries (org_id, work_date);
CREATE INDEX payments_org_paid_on_idx       ON payments (org_id, paid_on);
CREATE INDEX expenses_org_spent_on_idx      ON expenses (org_id, spent_on);
CREATE INDEX trips_org_driven_on_idx        ON trips (org_id, driven_on);
CREATE INDEX other_income_org_received_idx  ON other_income (org_id, received_on);
CREATE INDEX invoice_lines_org_id_idx       ON invoice_lines (org_id);
CREATE INDEX api_tokens_org_id_idx          ON api_tokens (org_id);
CREATE INDEX sessions_org_id_idx            ON sessions (org_id);
CREATE INDEX time_entries_user_id_idx       ON time_entries (user_id);

-- +goose Down
-- Going back puts every org's rows under global unique keys again, and merges
-- them into one dataset once 00003 drops org_id. That is only safe while there
-- is one org, so refuse otherwise instead of mixing or failing half way.
-- +goose StatementBegin
DO $$
BEGIN
    IF (SELECT count(*) FROM orgs) > 1 THEN
        RAISE EXCEPTION 'cannot roll back: % orgs exist and their data would be merged', (SELECT count(*) FROM orgs);
    END IF;
END $$;
-- +goose StatementEnd

DROP INDEX time_entries_user_id_idx, sessions_org_id_idx, api_tokens_org_id_idx, invoice_lines_org_id_idx,
    other_income_org_received_idx, trips_org_driven_on_idx, expenses_org_spent_on_idx,
    payments_org_paid_on_idx, time_entries_org_work_date_idx, invoices_org_issued_on_idx;
CREATE INDEX other_income_received_on_idx ON other_income (received_on);
CREATE INDEX trips_driven_on_idx ON trips (driven_on);
CREATE INDEX expenses_spent_on_idx ON expenses (spent_on);
CREATE INDEX payments_paid_on_idx ON payments (paid_on);
CREATE INDEX time_entries_work_date_idx ON time_entries (work_date);
CREATE INDEX invoices_issued_on_idx ON invoices (issued_on);

DROP INDEX time_entries_one_running;
CREATE UNIQUE INDEX time_entries_one_running ON time_entries ((true)) WHERE started_at IS NOT NULL;

ALTER TABLE other_income    DROP CONSTRAINT other_income_org_source_external_id_key;
ALTER TABLE trips           DROP CONSTRAINT trips_org_source_external_id_key;
ALTER TABLE receipts        DROP CONSTRAINT receipts_org_source_external_id_key;
ALTER TABLE expenses        DROP CONSTRAINT expenses_org_source_external_id_key;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_org_source_external_id_key;
ALTER TABLE vendors         DROP CONSTRAINT vendors_org_source_external_id_key;
ALTER TABLE categories      DROP CONSTRAINT categories_org_source_external_id_key;
ALTER TABLE payments        DROP CONSTRAINT payments_org_source_external_id_key;
ALTER TABLE time_entries    DROP CONSTRAINT time_entries_org_source_external_id_key;
ALTER TABLE invoices        DROP CONSTRAINT invoices_org_source_external_id_key;
ALTER TABLE projects        DROP CONSTRAINT projects_org_source_external_id_key;
ALTER TABLE clients         DROP CONSTRAINT clients_org_source_external_id_key;
ALTER TABLE other_income    ADD CONSTRAINT other_income_source_external_id_key    UNIQUE (source, external_id);
ALTER TABLE trips           ADD CONSTRAINT trips_source_external_id_key           UNIQUE (source, external_id);
ALTER TABLE receipts        ADD CONSTRAINT receipts_source_external_id_key        UNIQUE (source, external_id);
ALTER TABLE expenses        ADD CONSTRAINT expenses_source_external_id_key        UNIQUE (source, external_id);
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_source_external_id_key UNIQUE (source, external_id);
ALTER TABLE vendors         ADD CONSTRAINT vendors_source_external_id_key         UNIQUE (source, external_id);
ALTER TABLE categories      ADD CONSTRAINT categories_source_external_id_key      UNIQUE (source, external_id);
ALTER TABLE payments        ADD CONSTRAINT payments_source_external_id_key        UNIQUE (source, external_id);
ALTER TABLE time_entries    ADD CONSTRAINT time_entries_source_external_id_key    UNIQUE (source, external_id);
ALTER TABLE invoices        ADD CONSTRAINT invoices_source_external_id_key        UNIQUE (source, external_id);
ALTER TABLE projects        ADD CONSTRAINT projects_source_external_id_key        UNIQUE (source, external_id);
ALTER TABLE clients         ADD CONSTRAINT clients_source_external_id_key         UNIQUE (source, external_id);

ALTER TABLE recurring_runs DROP CONSTRAINT recurring_runs_org_id_rule_id_occurs_on_key;
ALTER TABLE recurring_runs ADD CONSTRAINT recurring_runs_rule_id_occurs_on_key UNIQUE (rule_id, occurs_on);
ALTER TABLE mileage_rates DROP CONSTRAINT mileage_rates_org_id_effective_from_key;
ALTER TABLE mileage_rates ADD CONSTRAINT mileage_rates_effective_from_key UNIQUE (effective_from);
ALTER TABLE invoices DROP CONSTRAINT invoices_org_id_number_key;
ALTER TABLE invoices ADD CONSTRAINT invoices_number_key UNIQUE (number);

ALTER TABLE business_settings DROP CONSTRAINT business_settings_org_id_key;
ALTER TABLE business_settings ADD COLUMN singleton boolean NOT NULL DEFAULT true UNIQUE CHECK (singleton);

ALTER TABLE sessions          ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE api_tokens        ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE business_settings ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE other_income      ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE mileage_rates     ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE trips             ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE recurring_runs    ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE receipts          ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE expenses          ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE recurring_rules   ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE vendors           ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE categories        ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE payments          ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE time_entries      ALTER COLUMN user_id DROP NOT NULL;
ALTER TABLE time_entries      ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE invoice_lines     ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE invoices          ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE projects          ALTER COLUMN org_id DROP NOT NULL;
ALTER TABLE clients           ALTER COLUMN org_id DROP NOT NULL;
