-- +goose Up
-- Step 4 of 4: a row can only point at a parent in its own org. The plain
-- foreign key would accept another org's id, so each link that can be
-- checked becomes (org_id, parent_id) -> parent (org_id, id).
--
-- Three links stay plain, because ON DELETE SET NULL on a composite key would
-- also null org_id, which Postgres 13 cannot limit to one column:
-- time_entries.invoice_line_id, expenses.recurring_rule_id and
-- recurring_runs.expense_id. The code checks the org for those, and the
-- cross-tenant tests cover them.

ALTER TABLE clients ADD CONSTRAINT clients_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE projects ADD CONSTRAINT projects_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE invoices ADD CONSTRAINT invoices_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE invoice_lines ADD CONSTRAINT invoice_lines_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE categories ADD CONSTRAINT categories_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE vendors ADD CONSTRAINT vendors_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE expenses ADD CONSTRAINT expenses_org_id_id_key UNIQUE (org_id, id);

ALTER TABLE projects DROP CONSTRAINT projects_client_id_fkey;
ALTER TABLE projects ADD CONSTRAINT projects_client_same_org FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE RESTRICT;
ALTER TABLE invoices DROP CONSTRAINT invoices_client_id_fkey;
ALTER TABLE invoices ADD CONSTRAINT invoices_client_same_org FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE RESTRICT;
ALTER TABLE invoice_lines DROP CONSTRAINT invoice_lines_invoice_id_fkey;
ALTER TABLE invoice_lines ADD CONSTRAINT invoice_lines_invoice_same_org FOREIGN KEY (org_id, invoice_id) REFERENCES invoices (org_id, id) ON DELETE CASCADE;
ALTER TABLE time_entries DROP CONSTRAINT time_entries_client_id_fkey;
ALTER TABLE time_entries ADD CONSTRAINT time_entries_client_same_org FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE RESTRICT;
ALTER TABLE time_entries DROP CONSTRAINT time_entries_project_id_fkey;
ALTER TABLE time_entries ADD CONSTRAINT time_entries_project_same_org FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, id) ON DELETE RESTRICT;
ALTER TABLE payments DROP CONSTRAINT payments_invoice_id_fkey;
ALTER TABLE payments ADD CONSTRAINT payments_invoice_same_org FOREIGN KEY (org_id, invoice_id) REFERENCES invoices (org_id, id) ON DELETE RESTRICT;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_vendor_id_fkey;
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_vendor_same_org FOREIGN KEY (org_id, vendor_id) REFERENCES vendors (org_id, id) ON DELETE RESTRICT;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_category_id_fkey;
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_category_same_org FOREIGN KEY (org_id, category_id) REFERENCES categories (org_id, id) ON DELETE RESTRICT;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_client_id_fkey;
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_client_same_org FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE RESTRICT;
ALTER TABLE expenses DROP CONSTRAINT expenses_vendor_id_fkey;
ALTER TABLE expenses ADD CONSTRAINT expenses_vendor_same_org FOREIGN KEY (org_id, vendor_id) REFERENCES vendors (org_id, id) ON DELETE RESTRICT;
ALTER TABLE expenses DROP CONSTRAINT expenses_category_id_fkey;
ALTER TABLE expenses ADD CONSTRAINT expenses_category_same_org FOREIGN KEY (org_id, category_id) REFERENCES categories (org_id, id) ON DELETE RESTRICT;
ALTER TABLE expenses DROP CONSTRAINT expenses_client_id_fkey;
ALTER TABLE expenses ADD CONSTRAINT expenses_client_same_org FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE RESTRICT;
ALTER TABLE receipts DROP CONSTRAINT receipts_expense_id_fkey;
ALTER TABLE receipts ADD CONSTRAINT receipts_expense_same_org FOREIGN KEY (org_id, expense_id) REFERENCES expenses (org_id, id) ON DELETE CASCADE;
ALTER TABLE recurring_runs DROP CONSTRAINT recurring_runs_rule_id_fkey;
ALTER TABLE recurring_runs ADD CONSTRAINT recurring_runs_rule_same_org FOREIGN KEY (org_id, rule_id) REFERENCES recurring_rules (org_id, id) ON DELETE CASCADE;
ALTER TABLE trips DROP CONSTRAINT trips_client_id_fkey;
ALTER TABLE trips ADD CONSTRAINT trips_client_same_org FOREIGN KEY (org_id, client_id) REFERENCES clients (org_id, id) ON DELETE RESTRICT;

-- +goose Down
ALTER TABLE trips DROP CONSTRAINT trips_client_same_org;
ALTER TABLE trips ADD CONSTRAINT trips_client_id_fkey FOREIGN KEY (client_id) REFERENCES clients (id) ON DELETE RESTRICT;
ALTER TABLE recurring_runs DROP CONSTRAINT recurring_runs_rule_same_org;
ALTER TABLE recurring_runs ADD CONSTRAINT recurring_runs_rule_id_fkey FOREIGN KEY (rule_id) REFERENCES recurring_rules (id) ON DELETE CASCADE;
ALTER TABLE receipts DROP CONSTRAINT receipts_expense_same_org;
ALTER TABLE receipts ADD CONSTRAINT receipts_expense_id_fkey FOREIGN KEY (expense_id) REFERENCES expenses (id) ON DELETE CASCADE;
ALTER TABLE expenses DROP CONSTRAINT expenses_client_same_org;
ALTER TABLE expenses ADD CONSTRAINT expenses_client_id_fkey FOREIGN KEY (client_id) REFERENCES clients (id) ON DELETE RESTRICT;
ALTER TABLE expenses DROP CONSTRAINT expenses_category_same_org;
ALTER TABLE expenses ADD CONSTRAINT expenses_category_id_fkey FOREIGN KEY (category_id) REFERENCES categories (id) ON DELETE RESTRICT;
ALTER TABLE expenses DROP CONSTRAINT expenses_vendor_same_org;
ALTER TABLE expenses ADD CONSTRAINT expenses_vendor_id_fkey FOREIGN KEY (vendor_id) REFERENCES vendors (id) ON DELETE RESTRICT;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_client_same_org;
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_client_id_fkey FOREIGN KEY (client_id) REFERENCES clients (id) ON DELETE RESTRICT;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_category_same_org;
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_category_id_fkey FOREIGN KEY (category_id) REFERENCES categories (id) ON DELETE RESTRICT;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_vendor_same_org;
ALTER TABLE recurring_rules ADD CONSTRAINT recurring_rules_vendor_id_fkey FOREIGN KEY (vendor_id) REFERENCES vendors (id) ON DELETE RESTRICT;
ALTER TABLE payments DROP CONSTRAINT payments_invoice_same_org;
ALTER TABLE payments ADD CONSTRAINT payments_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES invoices (id) ON DELETE RESTRICT;
ALTER TABLE time_entries DROP CONSTRAINT time_entries_project_same_org;
ALTER TABLE time_entries ADD CONSTRAINT time_entries_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects (id) ON DELETE RESTRICT;
ALTER TABLE time_entries DROP CONSTRAINT time_entries_client_same_org;
ALTER TABLE time_entries ADD CONSTRAINT time_entries_client_id_fkey FOREIGN KEY (client_id) REFERENCES clients (id) ON DELETE RESTRICT;
ALTER TABLE invoice_lines DROP CONSTRAINT invoice_lines_invoice_same_org;
ALTER TABLE invoice_lines ADD CONSTRAINT invoice_lines_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES invoices (id) ON DELETE CASCADE;
ALTER TABLE invoices DROP CONSTRAINT invoices_client_same_org;
ALTER TABLE invoices ADD CONSTRAINT invoices_client_id_fkey FOREIGN KEY (client_id) REFERENCES clients (id) ON DELETE RESTRICT;
ALTER TABLE projects DROP CONSTRAINT projects_client_same_org;
ALTER TABLE projects ADD CONSTRAINT projects_client_id_fkey FOREIGN KEY (client_id) REFERENCES clients (id) ON DELETE RESTRICT;
ALTER TABLE expenses DROP CONSTRAINT expenses_org_id_id_key;
ALTER TABLE recurring_rules DROP CONSTRAINT recurring_rules_org_id_id_key;
ALTER TABLE vendors DROP CONSTRAINT vendors_org_id_id_key;
ALTER TABLE categories DROP CONSTRAINT categories_org_id_id_key;
ALTER TABLE invoice_lines DROP CONSTRAINT invoice_lines_org_id_id_key;
ALTER TABLE invoices DROP CONSTRAINT invoices_org_id_id_key;
ALTER TABLE projects DROP CONSTRAINT projects_org_id_id_key;
ALTER TABLE clients DROP CONSTRAINT clients_org_id_id_key;
