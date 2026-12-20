-- +goose Up
-- The whole schema, written up front so parallel work never collides on
-- migration numbers (docs/DECISIONS.md). Money is always bigint cents.
--
-- Importable tables carry source + external_id (unique together) and the raw
-- record in source_data. Rows created here leave all three NULL.

-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email         text NOT NULL,
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_key ON users (lower(email));

CREATE TABLE sessions (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id              uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash           text NOT NULL UNIQUE,
    previous_token_hash  text,
    previous_valid_until timestamptz,
    rotated_at           timestamptz NOT NULL,
    expires_at           timestamptz NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_previous_token_hash_idx ON sessions (previous_token_hash);
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);

CREATE TABLE api_tokens (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name         text NOT NULL,
    token_hash   text NOT NULL UNIQUE,
    can_write    boolean NOT NULL DEFAULT false,
    last_used_at timestamptz,
    revoked_at   timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);

-- Exactly one row, inserted below.
CREATE TABLE business_settings (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    singleton            boolean NOT NULL DEFAULT true UNIQUE CHECK (singleton),
    name                 text NOT NULL DEFAULT '',
    address              text NOT NULL DEFAULT '',
    email                text NOT NULL DEFAULT '',
    next_invoice_number  bigint NOT NULL DEFAULT 1 CHECK (next_invoice_number > 0),
    payment_instructions text NOT NULL DEFAULT '',
    timezone             text NOT NULL DEFAULT 'America/Chicago',
    cutover_at           timestamptz, -- once set, the importer refuses to run
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);
INSERT INTO business_settings DEFAULT VALUES;

CREATE TABLE clients (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name               text NOT NULL CHECK (name <> ''),
    contact            text NOT NULL DEFAULT '',
    email              text NOT NULL DEFAULT '',
    address            text NOT NULL DEFAULT '',
    default_rate_cents bigint NOT NULL DEFAULT 0 CHECK (default_rate_cents >= 0),
    archived_at        timestamptz,
    source             text,
    external_id        text,
    source_data        jsonb,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);

CREATE TABLE projects (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id   uuid NOT NULL REFERENCES clients (id) ON DELETE RESTRICT,
    name        text NOT NULL CHECK (name <> ''),
    rate_cents  bigint CHECK (rate_cents >= 0), -- NULL: use the client's rate
    archived_at timestamptz,
    source      text,
    external_id text,
    source_data jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX projects_client_id_idx ON projects (client_id);

CREATE TABLE invoices (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id      uuid NOT NULL REFERENCES clients (id) ON DELETE RESTRICT,
    number         text NOT NULL UNIQUE CHECK (number <> ''),
    status         text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'sent', 'void')),
    issued_on      date NOT NULL,
    due_on         date NOT NULL,
    subtotal_cents bigint NOT NULL DEFAULT 0,
    tax_cents      bigint NOT NULL DEFAULT 0,
    total_cents    bigint NOT NULL DEFAULT 0,
    notes          text NOT NULL DEFAULT '',
    sent_at        timestamptz,
    source         text,
    external_id    text,
    source_data    jsonb,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX invoices_client_id_idx ON invoices (client_id);
CREATE INDEX invoices_issued_on_idx ON invoices (issued_on);

CREATE TABLE invoice_lines (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id   uuid NOT NULL REFERENCES invoices (id) ON DELETE CASCADE,
    description  text NOT NULL DEFAULT '',
    quantity     numeric(12, 4) NOT NULL DEFAULT 1,
    unit_cents   bigint NOT NULL,
    amount_cents bigint NOT NULL, -- before tax
    tax_name     text NOT NULL DEFAULT '',
    tax_rate     numeric(7, 4) NOT NULL DEFAULT 0 CHECK (tax_rate >= 0), -- percent
    position     integer NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX invoice_lines_invoice_id_idx ON invoice_lines (invoice_id);

CREATE TABLE time_entries (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id        uuid NOT NULL REFERENCES clients (id) ON DELETE RESTRICT,
    project_id       uuid REFERENCES projects (id) ON DELETE RESTRICT,
    work_date        date NOT NULL,
    duration_seconds integer NOT NULL DEFAULT 0 CHECK (duration_seconds >= 0),
    started_at       timestamptz, -- set only while a timer is running
    note             text NOT NULL DEFAULT '',
    billable         boolean NOT NULL DEFAULT true,
    invoice_line_id  uuid REFERENCES invoice_lines (id) ON DELETE SET NULL,
    source           text,
    external_id      text,
    source_data      jsonb,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX time_entries_client_id_idx ON time_entries (client_id);
CREATE INDEX time_entries_project_id_idx ON time_entries (project_id);
CREATE INDEX time_entries_work_date_idx ON time_entries (work_date);
CREATE INDEX time_entries_invoice_line_id_idx ON time_entries (invoice_line_id);
-- At most one running timer.
CREATE UNIQUE INDEX time_entries_one_running ON time_entries ((true)) WHERE started_at IS NOT NULL;

CREATE TABLE payments (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id   uuid NOT NULL REFERENCES invoices (id) ON DELETE RESTRICT,
    amount_cents bigint NOT NULL CHECK (amount_cents <> 0),
    paid_on      date NOT NULL,
    method       text NOT NULL DEFAULT '',
    note         text NOT NULL DEFAULT '',
    source       text,
    external_id  text,
    source_data  jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX payments_invoice_id_idx ON payments (invoice_id);
CREATE INDEX payments_paid_on_idx ON payments (paid_on);

CREATE TABLE categories (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name            text NOT NULL CHECK (name <> ''),
    schedule_c_line text NOT NULL DEFAULT '',
    source          text,
    external_id     text,
    source_data     jsonb,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);

CREATE TABLE vendors (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL CHECK (name <> ''),
    source      text,
    external_id text,
    source_data jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX vendors_name_idx ON vendors (lower(name));

CREATE TABLE recurring_rules (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    vendor_id      uuid REFERENCES vendors (id) ON DELETE RESTRICT,
    category_id    uuid REFERENCES categories (id) ON DELETE RESTRICT,
    client_id      uuid REFERENCES clients (id) ON DELETE RESTRICT,
    amount_cents   bigint NOT NULL,
    tax_cents      bigint NOT NULL DEFAULT 0,
    note           text NOT NULL DEFAULT '',
    frequency      text NOT NULL CHECK (frequency IN ('weekly', 'monthly', 'yearly')),
    interval_count integer NOT NULL DEFAULT 1 CHECK (interval_count > 0),
    anchor_date    date NOT NULL,
    next_on        date NOT NULL,
    ends_on        date, -- last day an occurrence may fall on
    active         boolean NOT NULL DEFAULT true,
    source         text,
    external_id    text,
    source_data    jsonb,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);

CREATE TABLE expenses (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    spent_on          date NOT NULL,
    vendor_id         uuid REFERENCES vendors (id) ON DELETE RESTRICT,
    category_id       uuid REFERENCES categories (id) ON DELETE RESTRICT,
    client_id         uuid REFERENCES clients (id) ON DELETE RESTRICT,
    amount_cents      bigint NOT NULL, -- total paid, tax included; negative is a refund
    tax_cents         bigint NOT NULL DEFAULT 0, -- the part of amount_cents that is tax
    note              text NOT NULL DEFAULT '',
    recurring_rule_id uuid REFERENCES recurring_rules (id) ON DELETE SET NULL,
    source            text,
    external_id       text,
    source_data       jsonb,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX expenses_spent_on_idx ON expenses (spent_on);
CREATE INDEX expenses_vendor_id_idx ON expenses (vendor_id);
CREATE INDEX expenses_category_id_idx ON expenses (category_id);
CREATE INDEX expenses_client_id_idx ON expenses (client_id);
CREATE INDEX expenses_recurring_rule_id_idx ON expenses (recurring_rule_id);

CREATE TABLE receipts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    expense_id   uuid NOT NULL REFERENCES expenses (id) ON DELETE CASCADE,
    filename     text NOT NULL,
    content_type text NOT NULL,
    bytes        bytea NOT NULL,
    source       text,
    external_id  text,
    source_data  jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX receipts_expense_id_idx ON receipts (expense_id);

-- One row per occurrence already generated. Kept when the expense is deleted,
-- so a deleted expense stays deleted.
CREATE TABLE recurring_runs (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    rule_id    uuid NOT NULL REFERENCES recurring_rules (id) ON DELETE CASCADE,
    occurs_on  date NOT NULL,
    expense_id uuid REFERENCES expenses (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (rule_id, occurs_on)
);
CREATE INDEX recurring_runs_expense_id_idx ON recurring_runs (expense_id);

CREATE TABLE trips (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    driven_on   date NOT NULL,
    miles       numeric(10, 2) NOT NULL CHECK (miles > 0),
    origin      text NOT NULL DEFAULT '',
    destination text NOT NULL DEFAULT '',
    purpose     text NOT NULL DEFAULT '',
    client_id   uuid REFERENCES clients (id) ON DELETE RESTRICT,
    source      text,
    external_id text,
    source_data jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX trips_driven_on_idx ON trips (driven_on);
CREATE INDEX trips_client_id_idx ON trips (client_id);

CREATE TABLE mileage_rates (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    effective_from date NOT NULL UNIQUE,
    cents_per_mile numeric(8, 3) NOT NULL CHECK (cents_per_mile >= 0),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- +goose StatementBegin
DO $$
DECLARE
    t text;
BEGIN
    FOR t IN
        SELECT table_name FROM information_schema.columns
        WHERE table_schema = current_schema() AND column_name = 'updated_at'
    LOOP
        EXECUTE format('CREATE TRIGGER %I BEFORE UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION set_updated_at()',
                       t || '_set_updated_at', t);
    END LOOP;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE mileage_rates, trips, recurring_runs, receipts, expenses, recurring_rules,
    vendors, categories, payments, time_entries, invoice_lines, invoices, projects,
    clients, business_settings, api_tokens, sessions, users;
DROP FUNCTION set_updated_at();
