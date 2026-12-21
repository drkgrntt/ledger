# FreshBooks notes

**Probed against the real API on 2026-12-20** (read-only; one page of each resource, then
all pages of invoices, expenses, payments and clients). The "From the SDK" table below
was confirmed unless noted. FreshBooks' docs site refuses automated fetches, so the
source was the official Python SDK.

## Run the probe (checkpoint 0)

1. In FreshBooks, open Developer settings and create an app with redirect URI
   `https://localhost/callback`.
2. Add to `.env`: `FRESHBOOKS_CLIENT_ID`, `FRESHBOOKS_CLIENT_SECRET`,
   `FRESHBOOKS_REDIRECT_URI` (the same URI).
3. `go run ./cmd/import auth`, open the link, allow access. The browser lands on
   a page that does not load; copy `code=` from its address.
4. `go run ./cmd/import auth -code THE_CODE`
5. `go run ./cmd/import probe`

If the app form asks for scopes, pick every read scope. Output goes to
`tmp/freshbooks-probe/` and holds real financial data.

## Running the import

Three commands, in this order. Each reads or writes real financial data.

1. `go run ./cmd/import fetch` reads the API (GETs only, every page, 100 a page) and
   saves one JSON file per resource in `tmp/freshbooks-raw/`. Deleted and archived clients
   are fetched too. It retries 429 and 5xx up to 5 times, waiting for `Retry-After`. If any
   resource fails, nothing is written.
2. `go run ./cmd/import run` maps those files into the database. **Dry run by default**:
   the whole import runs in one transaction and is rolled back, so constraint errors show.
   `go run ./cmd/import run --apply` commits that same transaction (all or nothing).
3. `go run ./cmd/import reconcile` compares the files with the database. Exit status 1 if
   anything differs.

`run` never calls the API. The database comes from the usual `DB_*` variables; the first
line printed is the mode (`DRY RUN` or `APPLY`) and the database and host. With
`APP_ENV=production`, `--apply` also needs `--i-know-this-is-production`. It refuses to
run at all (dry run included) once `business_settings.cutover_at` is set.

**Order inside `run`:** clients, projects, categories, vendors, invoices (and lines),
payments, expenses, recurring profiles, time entries, other income. Everything upserts on
`source` + `external_id`, so a second `--apply` creates nothing and reports every row
unchanged.

**What the dry run prints:** created / updated / unchanged / skipped per resource, then
one line per skipped record (id and reason only, never names or amounts), then notes:
`N receipts not imported` and whether the next invoice number was raised.

**Skipped on purpose:** payments, expenses and other income with `vis_state` not 0; time
entries that are `internal` or still running. Time on a void invoice stays unbilled.

**Stops with an error** (nothing is written): a status, recurrence or currency it does not
recognise, a second tax on a line, a discount, an expense with a tax, a total that does
not match its lines, or a record pointing at something that was not imported.

**Reading `reconcile`:** one table per year, FreshBooks (summed from the raw files,
without the importer's mapping) beside ledger (from `internal/reports`): invoiced,
collected, other income, expenses in total and by category, hours, P&L, and record counts.
`<-- differs` marks a mismatch, and each one is listed again as a `DIFF` line. Records
that `run` skipped are listed at the end and left out of the sums, so they never show as
differences. Zero differences is the goal; a difference that you understand is fine, but
write it down.

Imported invoices get `sent_at` at midnight of the invoice date in the business timezone
(the API does not say when they were sent).

## From the SDK

| Thing | Value |
|---|---|
| Sign in | `auth.freshbooks.com/oauth/authorize`, tokens at `api.freshbooks.com/auth/oauth/token` (form encoded) |
| Accounting paths | `/accounting/account/{account_id}/...`, list under `response.result`, paging inside `result` |
| Project and time paths | `/projects/business/{business_id}/...`, `/timetracking/business/{business_id}/...`, paging under `meta` |
| Paging | `page`, `per_page` (max 100) |
| Includes | `include[]=lines` on accounting paths |
| Deletes | Mostly soft: `vis_state = 1`. The importer must skip those |

## Answers to the unknowns

| Question | Answer |
|---|---|
| Where are the ids? | `users/me` → `response.business_memberships[0].business`: `account_id` (accounting paths) and `id` (the business id for projects and time tracking) |
| Receipts | Attachment download is **still unknown**. The importer skips receipts and says so; revisit if one ever appears |
| Recurring expenses | Yes: `expenses/expense_profiles` (`frequency`, `start_date`, `end_date`, `is_infinite`, `number_remaining`, `last_expenseid`, `vendor`, `categoryid`, `amount`) |
| Two taxes per line | Fields exist (`taxName1/2`, `taxAmount1/2`, `compounded_tax`), The importer refuses a line with a second tax rather than drop it |
| Income without an invoice | Yes: `other_income` (`amount`, `date`, `category_name`, `payment_type`, `source`, `note`, `incomeid`). Goes into the `other_income` table (migration 2) |
| Invoice number format | Seven digits, no prefix. Matches `next_invoice_number` |
| Rate limits | Not hit in about 20 requests in a row |

## Shapes that matter for the importer

- **Money** is `{"amount": "123.45", "code": "USD"}`. Parse the string to cents; never a float.
- **Invoices**: `invoice_number`, `create_date` and `due_date` (`YYYY-MM-DD`), `customerid`,
  `status` (4 = paid) and `v3_status`, `display_status` (`sent`, `viewed`), `vis_state`,
  `lines[]`. Line: `name`, `description`, `qty` (string), `unit_cost`, `amount`, `type`,
  `modern_project_id`, `modern_time_entries[]` (the link from a line to the time it billed).
  The line amounts always sum to the invoice total.
- **Payments**: `invoiceid`, `date`, `amount`, `type`, `note`, `vis_state`.
- **Recurrence** is a short code: `m`, `y`, `w`, `2w`, `3m`. **`active` is true on every time entry**; a running timer is `timer.is_running`.
- **Time entries** (`/timetracking/business/{id}/time_entries`, `meta` for paging): `started_at`
  (UTC), `local_started_at`, `local_timezone`, `duration` in seconds, `client_id`, `project_id`,
  `service_id`, `note` (can be null), `billable`, `billed`, `internal`, `active`.
- **Soft deletes**: `vis_state` 0 active, 1 deleted, 2 archived. The default client list returns
  only active clients. Fetch `?search[vis_state]=1` and `=2` as well, or invoices point at
  clients that were never imported.
- Dates in accounting records are `YYYY-MM-DD`; the time entries use RFC 3339 UTC.

## Raw output

`tmp/freshbooks-probe/` holds real financial data and is gitignored. Delete it after the import.

### Mileage

There is no mileage API. Download the Mileage Tracking Report CSV for each year into
`tmp/freshbooks-exports/` (names starting `mileage_tracking`), then:

    go run ./cmd/import mileage            # dry run
    go run ./cmd/import mileage --apply    # write

Dates in the file are UTC and are stored as the date in the business timezone. A trip's
external id is its start, end and miles. Anything not `business`, bad miles, or a
Subtotal that differs from the trips is an error. FreshBooks' deduction column is ignored;
the deduction is recomputed from this app's mileage rates.
