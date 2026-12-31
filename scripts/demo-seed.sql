-- Gives the demo account a fresh set of made-up data, dated around today.
-- Safe to run as often as you like: it only deletes rows belonging to the demo
-- account, and it runs in one transaction. scripts/demo-reset.sh runs it.

BEGIN;

INSERT INTO orgs (id, name) VALUES ('de300000-0000-4000-8000-000000000001', 'Demo')
    ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, email, password_hash)
    VALUES ('de300000-0000-4000-8000-000000000002', 'demo@example.com', '!')
    ON CONFLICT (id) DO NOTHING;
INSERT INTO memberships (user_id, org_id, role)
    VALUES ('de300000-0000-4000-8000-000000000002', 'de300000-0000-4000-8000-000000000001', 'member')
    ON CONFLICT (user_id, org_id) DO UPDATE SET role = 'member';

CREATE TEMP TABLE demo ON COMMIT DROP AS
    SELECT 'de300000-0000-4000-8000-000000000001'::uuid AS org,
           'de300000-0000-4000-8000-000000000002'::uuid AS usr;

-- Children first: most of these refuse to be deleted while something uses them.
DELETE FROM recurring_runs    WHERE org_id = (SELECT org FROM demo);
DELETE FROM receipts          WHERE org_id = (SELECT org FROM demo);
DELETE FROM time_entries      WHERE org_id = (SELECT org FROM demo);
DELETE FROM payments          WHERE org_id = (SELECT org FROM demo);
DELETE FROM invoice_lines     WHERE org_id = (SELECT org FROM demo);
DELETE FROM invoices          WHERE org_id = (SELECT org FROM demo);
DELETE FROM expenses          WHERE org_id = (SELECT org FROM demo);
DELETE FROM recurring_rules   WHERE org_id = (SELECT org FROM demo);
DELETE FROM trips             WHERE org_id = (SELECT org FROM demo);
DELETE FROM other_income      WHERE org_id = (SELECT org FROM demo);
DELETE FROM projects          WHERE org_id = (SELECT org FROM demo);
DELETE FROM clients           WHERE org_id = (SELECT org FROM demo);
DELETE FROM vendors           WHERE org_id = (SELECT org FROM demo);
DELETE FROM categories        WHERE org_id = (SELECT org FROM demo);
DELETE FROM mileage_rates     WHERE org_id = (SELECT org FROM demo);
DELETE FROM business_settings WHERE org_id = (SELECT org FROM demo);
DELETE FROM api_tokens        WHERE org_id = (SELECT org FROM demo);

INSERT INTO business_settings (org_id, name, address, email, next_invoice_number, payment_instructions)
SELECT org, 'Riverbend Web Studio', E'14 Mill Street\nRiverbend, MO 64000', 'demo@example.com', 1013,
       'Check or bank transfer within 14 days.' FROM demo;

INSERT INTO clients (org_id, name, contact, email, address, default_rate_cents)
SELECT demo.org, v.name, v.contact, v.email, '', v.rate * 100 FROM demo, (VALUES
    ('Harbor & Pine Bakery',    'Nora Bell',   'nora@example.com',   95),
    ('Copperline Dental',       'Dana Ortiz',  'dana@example.com',  110),
    ('Fieldstone Landscaping',  'Marcus Hale', 'marcus@example.com', 95),
    ('Meadowlark Music School', 'Priya Raman', 'priya@example.com',  85)
) v(name, contact, email, rate);

INSERT INTO projects (org_id, client_id, name)
SELECT c.org_id, c.id, v.name FROM (VALUES
    ('Harbor & Pine Bakery', 'Online ordering'),
    ('Copperline Dental', 'Reminder texts'),
    ('Fieldstone Landscaping', 'Website'),
    ('Meadowlark Music School', 'Lesson scheduling')
) v(client, name)
JOIN clients c ON c.name = v.client AND c.org_id = (SELECT org FROM demo);

-- One invoice a month for eleven months, then a few still open.
-- "ago" is how many days back it was issued.
CREATE TEMP TABLE demo_invoices ON COMMIT DROP AS
SELECT * FROM (
    SELECT 1000 + n AS number,
           (ARRAY['Harbor & Pine Bakery','Copperline Dental','Fieldstone Landscaping','Meadowlark Music School'])[1 + n % 4] AS client,
           'sent'::text AS status, (12 - n) * 30 + 5 AS ago,
           (ARRAY[18, 24, 30, 16])[1 + n % 4] + n AS hours, true AS paid
    FROM generate_series(1, 9) n
    UNION ALL VALUES
        (1010, 'Harbor & Pine Bakery',    'sent',  40, 22, false),
        (1011, 'Copperline Dental',       'sent',  10, 14, false),
        (1012, 'Fieldstone Landscaping',  'draft',  0,  9, false)
) v;

INSERT INTO invoices (org_id, client_id, number, status, issued_on, due_on, subtotal_cents, total_cents, sent_at)
SELECT c.org_id, c.id, d.number::text, d.status, CURRENT_DATE - d.ago, CURRENT_DATE - d.ago + 14,
       d.hours * c.default_rate_cents, d.hours * c.default_rate_cents,
       CASE WHEN d.status = 'sent' THEN now() - d.ago * interval '1 day' END
FROM demo_invoices d
JOIN clients c ON c.name = d.client AND c.org_id = (SELECT org FROM demo);

INSERT INTO invoice_lines (org_id, invoice_id, description, quantity, unit_cents, amount_cents)
SELECT i.org_id, i.id, 'Design and development', d.hours, c.default_rate_cents, i.total_cents
FROM demo_invoices d
JOIN invoices i ON i.number = d.number::text AND i.org_id = (SELECT org FROM demo)
JOIN clients c ON c.id = i.client_id;

INSERT INTO payments (org_id, invoice_id, amount_cents, paid_on, method)
-- The latest one paid just now, so the current month always shows income.
SELECT i.org_id, i.id, i.total_cents,
       CASE WHEN i.number = '1009'
            THEN GREATEST(date_trunc('month', CURRENT_DATE)::date, CURRENT_DATE - 3)
            ELSE LEAST(i.issued_on + 9, CURRENT_DATE) END,
       'Check'
FROM demo_invoices d
JOIN invoices i ON i.number = d.number::text AND i.org_id = (SELECT org FROM demo)
WHERE d.paid;

INSERT INTO time_entries (org_id, user_id, client_id, project_id, work_date, duration_seconds, note)
SELECT p.org_id, (SELECT usr FROM demo), p.client_id, p.id, CURRENT_DATE - v.ago, (v.hours * 3600)::int, v.note
FROM (VALUES
    ('Online ordering',   0, 2.5,  'Pickup time picker'),
    ('Reminder texts',    1, 1.75, 'Message wording and opt-out'),
    ('Website',           2, 3.0,  'Quote form'),
    ('Lesson scheduling', 3, 1.5,  'Discovery call notes'),
    ('Online ordering',   4, 4.0,  'Order summary page'),
    ('Website',           6, 2.25, 'Photo gallery')
) v(project, ago, hours, note)
JOIN projects p ON p.name = v.project AND p.org_id = (SELECT org FROM demo);

INSERT INTO categories (org_id, name, schedule_c_line)
SELECT demo.org, v.name, v.line FROM demo, (VALUES
    ('Software and hosting', '27a'), ('Office supplies', '18'), ('Advertising', '8'), ('Meals', '24b')
) v(name, line);

INSERT INTO vendors (org_id, name)
SELECT demo.org, v.name FROM demo, (VALUES
    ('Cloud host'), ('Domain registrar'), ('Print shop'), ('Corner Cafe')
) v(name);

INSERT INTO recurring_rules (org_id, vendor_id, category_id, amount_cents, note, frequency, anchor_date, next_on)
SELECT v.org_id, v.id, c.id, 2400, 'Server', 'monthly', CURRENT_DATE + 12, CURRENT_DATE + 12
FROM vendors v JOIN categories c ON c.org_id = v.org_id AND c.name = 'Software and hosting'
WHERE v.name = 'Cloud host' AND v.org_id = (SELECT org FROM demo);

INSERT INTO expenses (org_id, spent_on, vendor_id, category_id, amount_cents, note)
SELECT ve.org_id, CURRENT_DATE - (m.n * 30 + e.ago), ve.id, c.id, e.cents, e.note
FROM generate_series(0, 10) m(n)
CROSS JOIN (VALUES
    ('Cloud host',       'Software and hosting', 18, 2400, 'Server'),
    ('Domain registrar', 'Software and hosting',  3, 1500, 'Domain renewal'),
    ('Corner Cafe',      'Meals',                 9, 2275, 'Client coffee'),
    ('Print shop',       'Advertising',          14, 4800, 'Business cards and flyers')
) e(vendor, category, ago, cents, note)
JOIN vendors ve ON ve.name = e.vendor AND ve.org_id = (SELECT org FROM demo)
JOIN categories c ON c.name = e.category AND c.org_id = ve.org_id
-- The last two happen now and then, not every month.
WHERE e.vendor = 'Cloud host' OR e.vendor = 'Corner Cafe' OR m.n % 4 = 1;

INSERT INTO mileage_rates (org_id, effective_from, cents_per_mile)
SELECT org, date_trunc('year', CURRENT_DATE - 400)::date, 70 FROM demo;

INSERT INTO trips (org_id, driven_on, miles, origin, destination, purpose, client_id)
SELECT c.org_id, CURRENT_DATE - v.ago, v.miles, 'Office', c.name, v.purpose, c.id
FROM (VALUES
    ('Harbor & Pine Bakery', 4, 12.4, 'Walk through pickup orders'),
    ('Copperline Dental', 17, 28.0, 'Proposal meeting'),
    ('Fieldstone Landscaping', 33, 19.6, 'Site photos')
) v(client, ago, miles, purpose)
JOIN clients c ON c.name = v.client AND c.org_id = (SELECT org FROM demo);

INSERT INTO other_income (org_id, received_on, amount_cents, payer, category, method, note)
SELECT org, CURRENT_DATE - 50, 25000, 'Riverbend Library', 'Speaking', 'Check', 'Workshop on small business websites' FROM demo;

COMMIT;
