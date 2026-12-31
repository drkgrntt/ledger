-- +goose Up
-- A member who paid an expense out of pocket, and the day the business paid
-- them back. NULL means the business paid. No check ties the two: deleting an
-- account nulls the person on a paid-back row, so the app enforces it.
ALTER TABLE expenses ADD COLUMN paid_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE expenses ADD COLUMN paid_back_on date;
CREATE INDEX expenses_owed_idx ON expenses (org_id, paid_by_user_id)
    WHERE paid_by_user_id IS NOT NULL AND paid_back_on IS NULL;

-- +goose Down
DROP INDEX expenses_owed_idx;
ALTER TABLE expenses DROP COLUMN paid_back_on;
ALTER TABLE expenses DROP COLUMN paid_by_user_id;
