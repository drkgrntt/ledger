# Plan

`ledger` is a placeholder name. A small multi-tenant replacement for FreshBooks.

## Goal and done

Cancel FreshBooks without losing records or tax reporting.

Done means: history is imported and totals match FreshBooks, the app is deployed behind auth, backups restore, and recurring expenses run on their own.

## Scope

In: clients, time, invoices, payments (records only), expenses with receipts, recurring expenses, mileage, profit and loss, charts, CSV export, FreshBooks import, MCP.

Out: moving money, bank feeds, multiple users or businesses, client portal, multiple currencies, payroll, double-entry accounting, receipt OCR, mobile app (the site installs to a home screen, with no offline mode). Ask before adding any of these.

## Settled

Sending an invoice emails it to the client with the PDF attached. There is no public view link. The PDF can also be downloaded and sent by hand.

## Assumptions to confirm

| Assumption | If wrong |
|---|---|
| Cash-basis P&L (income counts when paid) | Report queries change |
| USD only | Add a currency column before import |
| One person, one business | Significant rework |
| Subdomain `ledger.example.com` | Config only |

## Stack

Follows Resonance unless noted.

- Go, Fiber v2, templ, htmx, plain CSS and JS
- Postgres, `database/sql` with pgx, plain SQL (no ORM)
- goose migrations, embedded, run on startup
- gocron for scheduled jobs, `slog` for logs
- Mailgun for email, Cloudflare R2 for backups
- Docker Compose on `debian`, `network_mode: host`, nginx in front
- Sessions copied from the journal app (hashed random token, rotation)

Reasons are in [DECISIONS.md](DECISIONS.md).

## Layout

```
cmd/api          server
cmd/createorg    make an org and print its id
cmd/createuser   make an account in an org, add one to another org, remove one from an org, or reset a password (no web signup)
cmd/import       FreshBooks import
internal/database      connection, migrations
internal/auth          sessions, passwords, API tokens
internal/<domain>      clients, timetracking, invoicing, expenses, mileage,
                       reports: all rules and SQL live here
internal/server        controllers (self-registering), middleware, jobs
internal/mcp           tools, calling the domain packages
internal/importer      FreshBooks API and CSV readers
internal/views         templ
web/static             CSS, JS
```

Controllers and MCP tools are thin. Neither writes SQL.

Controllers register themselves in `init()` (journal pattern), so parallel work never edits a shared routes file.

## Data model

All money is `bigint` cents. All tables get `id uuid`, `created_at`, `updated_at`. Importable tables also get `source`, `external_id` (unique together) and `source_data jsonb` (the raw record).

| Table | Key columns |
|---|---|
| `users` | email, password_hash |
| `sessions` | user_id, token_hash, previous_token_hash, expires_at |
| `api_tokens` | name, token_hash, can_write, created_by_user_id (nullable), last_used_at, revoked_at |
| `business_settings` | name, address, email, next_invoice_number, payment_instructions |
| `clients` | name, contact, email, address, default_rate_cents, archived_at |
| `projects` | client_id, name, rate_cents, archived_at |
| `time_entries` | client_id, project_id, work_date, duration_seconds, started_at (running timer), note, billable, invoice_line_id |
| `invoices` | client_id, number (unique), status, issued_on, due_on, subtotal_cents, tax_cents, total_cents, notes, sent_at |
| `invoice_lines` | invoice_id, description, quantity, unit_cents, amount_cents, tax_name, tax_rate, position |
| `payments` | invoice_id, amount_cents, paid_on, method, note |
| `categories` | name, schedule_c_line |
| `vendors` | name |
| `expenses` | spent_on, vendor_id, category_id, client_id, amount_cents, tax_cents, note, recurring_rule_id |
| `receipts` | expense_id, filename, content_type, bytes |
| `recurring_rules` | template fields, frequency, interval, anchor_date, next_on, ends_on, active |
| `recurring_runs` | rule_id, occurs_on (unique together), expense_id |
| `trips` | driven_on, miles, origin, destination, purpose, client_id |
| `mileage_rates` | effective_from, cents_per_mile (thousandths allowed) |

### Rules

- Invoice status stored: `draft`, `sent`, `void`. Paid, partial and overdue are computed from payments and `due_on`.
- Imported invoice totals are kept as imported, never recalculated.
- New line amounts round half up per line, then sum.
- A sent invoice is not deleted, only voided. Its number is never reused.
- Time on an invoice line is locked. Voiding releases it.
- Recurring job: runs daily and on startup, catches up missed dates, inserts into `recurring_runs` in the same transaction as the expense. So it is safe to run twice, and a deleted expense stays deleted.
- Monthly rules on the 29th to 31st use the last day of short months, then return to the anchor day.
- Editing a rule never changes past expenses.
- Dates are plain dates. Timezone comes from one business setting. In the web UI, "today" and
  timestamps use the browser's zone instead (the `tz` cookie), falling back to that setting; MCP,
  jobs and imports always use the setting.
- Mileage rates are entered by the user. Don't hardcode a rate.

## Security

- Every route requires auth except login, health, static files and `/request-access` (GET only, off unless `ACCESS_FORM_URL` is set). A test walks the route table and fails on any unprotected route.
- No signup page. bcrypt passwords, rate-limited login, `HttpOnly` `Secure` `SameSite=Lax` cookie, origin check on writes.
- Receipts: 10 MB limit, image and PDF only, type sniffed, served as downloads with `nosniff`.
- API and MCP tokens are stored hashed and revocable.

## FreshBooks import

Sources: the API for most records, CSV for mileage.

1. Register an OAuth app in FreshBooks (the user does this).
2. **Probe first:** fetch one page of each resource into `tmp/` (gitignored) and write down what really comes back. Don't build mappers from docs alone.
3. Pull and store raw JSON, then map. Order: clients, projects, categories, vendors, invoices, payments, expenses, receipts, recurring profiles, time entries.
4. Mileage: parse the Mileage Tracking Report CSV (web app, Reports, Accounting Reports).
5. Upsert on `source` + `external_id`, so re-running is safe.
6. `--dry-run` by default, `--apply` to write. Unknown currency, status or field type is an error, not a guess.
7. Reconcile: per year, compare invoiced, collected, expenses by category, hours and miles against the FreshBooks reports. Print every difference.

Imported recurring profiles arrive **inactive**, with `next_on` after the last imported occurrence. They are switched on only after the final import, so nothing is created twice.

Imports stop at cutover. Re-importing later would overwrite edits made here, so the command refuses once cutover is marked.

## Screens

Dashboard, clients, time (with timer), invoices (list, edit, PDF, send, record payment), expenses, recurring, mileage, reports, settings (business, categories, rates, API tokens, export). Works on a phone.

## Reports

- Profit and loss by date range and tax year, grouped by category and Schedule C line, with mileage deduction shown separately.
- Outstanding and overdue invoices, hours by client, income and expense by month.
- Charts are server-rendered SVG.
- CSV for every report and every table, plus a zip of receipts.

The P&L is a summary for tax prep, not tax advice. Check the category mapping against a past return.

## MCP

Official Go SDK, streamable HTTP at `/mcp`, bearer token.

- Read: search clients, time, invoices, expenses, trips; P&L; outstanding.
- Write (token needs `can_write`): log time, create expense, log trip, draft invoice, record payment, manage recurring rules, add clients, void invoices, edit business settings (not email or payment instructions), categories and mileage rates.
- No delete, no send, no API tokens or account. Those stay in the UI.

## Checkpoints

Each ends with build and tests passing, docs updated, a local commit, and a stop for review.

| # | What | Who | Done when |
|---|---|---|---|
| 0 | Probe FreshBooks, needs the OAuth app | main session | Field notes written to `docs/freshbooks.md` |
| 1 | Foundation: full schema, auth, layout, nav, test harness, Dockerfile, compose, Makefile | one agent | Log in locally, route auth test passes |
| 2a | Clients, projects, time, timer | parallel | Tests for each rule above |
| 2b | Invoices, payments, PDF | parallel | |
| 2c | Expenses, receipts, recurring, mileage | parallel | |
| 3 | Import and reconciliation, email sending | main + one agent | Differences are zero or explained |
| 4 | Reports, charts, export | parallel with 5 | P&L matches FreshBooks for last year |
| 5 | MCP and API tokens | parallel with 4 | Works from Claude Code |
| 6 | Deploy, backups, restore test | main, **explicit go-ahead** | Live URL answers, restore proven |

Checkpoint 0 does not block 1 or 2, but it can change the schema, so do it first if possible.

Time entries link to invoice lines, so 2a and 2b share one function: "create invoice lines from unbilled time". 2b owns it.

## How agents work

- Main session holds decisions, writes specs, reviews diffs, merges, runs the full suite.
- Each subagent gets its own worktree and a self-contained spec: goal, files it may touch, patterns to copy, rules, how to verify.
- Only checkpoint 1 adds schema. Later schema changes go through the main session, so migration numbers don't collide.
- Subagents don't commit, push, deploy, decide product questions or touch secrets.
- Tests use testcontainers Postgres, so parallel agents don't share a database.
- Security review after 1 and before 6. Edge-case review after 2.

## Cutover

1. Before anything else: download FreshBooks reports and CSVs for all years. They are the fallback and the answer key.
2. Import, reconcile, deploy, use both briefly.
3. Pick a cutover date (January 1 is clean, but correctness matters more).
4. Final import, mark cutover, turn on recurring rules.
5. Restore a backup once. Then cancel FreshBooks.
