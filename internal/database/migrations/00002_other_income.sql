-- +goose Up
-- Money received that is not a payment on an invoice (FreshBooks "other income").
CREATE TABLE other_income (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    received_on  date NOT NULL,
    amount_cents bigint NOT NULL CHECK (amount_cents <> 0),
    payer        text NOT NULL DEFAULT '',
    category     text NOT NULL DEFAULT '',
    method       text NOT NULL DEFAULT '',
    note         text NOT NULL DEFAULT '',
    source       text,
    external_id  text,
    source_data  jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX other_income_received_on_idx ON other_income (received_on);
CREATE TRIGGER other_income_set_updated_at BEFORE UPDATE ON other_income
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE other_income;
