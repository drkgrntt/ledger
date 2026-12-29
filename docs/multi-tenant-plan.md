# Multi-tenant plan

Written 2026-12-22 on branch `multi-tenant`. Read-only survey of the code; no
code or schema was changed. Numbers below were counted from the tree, not
estimated. Items marked UNVERIFIED need a check before the build.

## Decisions and build status (updated 2026-12-24)

Decided by the owner: build multi-tenant (not the second copy below); one `role`
column (`owner`, `member`) from day one, with one `RequireOwner` gate on the
business profile, API tokens and members; equal access to records otherwise; the
running timer is per person; many orgs per user with a switcher in the top bar;
separate logins in pipeline and ledger; the 12 tenancy rules stay as written.

Built on this branch (not merged, not deployed):

- Migrations `00003` (tables, nullable `org_id`), `00004` (backfill into one
  "Personal" org with every existing user as owner; time entries go to the
  oldest user), `00005` (`NOT NULL`, `UNIQUE (org_id)` on settings instead of the
  singleton, org-leading uniques and indexes, per-person running-timer index),
  `00006` (composite foreign keys, so a row cannot point at another org's
  record). The plan said one migration; the schema-change skill asks for the
  backfill to be its own step.
- `internal/orgctx` (fails closed), every domain query takes the org from it,
  sessions carry the current org, API tokens belong to one org. Time logged over
  MCP and by `cmd/import -org` goes to the org's oldest owner.
- Per-org invoice numbers, business profile, export (static per-table queries)
  and recurring-expense job (each org on its own timezone).
- `createorg`, and `createuser` that only creates (`-join` and `-reset` are
  separate, and `-remove` takes an account out). A password reset signs that account out and leaves the org's API
  tokens.
- Failed logins: 10 an hour per address and account, 100 per account from anywhere, no cap across accounts (so nobody can block every login).
- The last owner of an org cannot be demoted; the export is owner-only.
- Rollback (00005 Down) is refused once a second org exists.
- Members screen (2026-12-27, branch `members-screen`): `/settings/members`, owner-only. Adding people stays on `createuser`. Not built: row-level
  security.
- Token makers (2026-12-27, branch `token-creator`, migration 00007): `api_tokens.created_by_user_id`
  (nullable, `ON DELETE SET NULL`; old tokens stay NULL, shown as "unknown"). Removing a member
  revokes the tokens they made in that org and stops their running timer, in the removal's
  transaction. NULL-maker tokens, a role change, and the person's tokens in other orgs are not
  touched. `createuser -remove` runs the same service method.
- Known gap: three links are plain foreign keys because Postgres 13 could not
  `SET NULL` one column of a composite key (17 can, so these could now be real foreign keys): `time_entries.invoice_line_id`,
  `expenses.recurring_rule_id`, `recurring_runs.expense_id`. The code checks
  their org.

## Why this exists

If a second business (a partnership with another person) needs its own books,
or a partner needs a login, today's single-business design does not allow it.
`DECISIONS.md` says "one user, no multi-user" on purpose. This plan says what
changing that would take, and compares it with the much cheaper option of
running a second copy.

## What is single-tenant today

| Area | Today | Where |
|---|---|---|
| Business profile | One row, enforced by `singleton boolean UNIQUE CHECK` | `business_settings`, `internal/settings` |
| Invoice numbers | One global counter, `invoices.number UNIQUE` | `business_settings.next_invoice_number`, `invoices` |
| Running timer | At most one in the whole database | unique index `time_entries_one_running ON ((true))` |
| Mileage rates | `effective_from UNIQUE` across the database | `mileage_rates` |
| Imported rows | `UNIQUE (source, external_id)` across the database | 12 tables |
| Users and sessions | Any user sees everything. `createuser` upserts by email | `users`, `sessions`, `cmd/createuser` |
| API tokens (MCP) | Not tied to anything. Only `can_write` | `api_tokens`, `internal/server/mcp.go` |
| Recurring job | Scans every rule in the database | `internal/server/jobs/recurring_expenses.go` |
| Backup | Whole-database `pg_dump` to object storage | `internal/backup`, `jobs/backup.go` |
| Cutover | `business_settings.cutover_at` blocks the importer | `internal/importer` |

Already helpful: a real `users` table with unique emails, session rotation,
CSRF and origin checks, a login rate limit, and `RequireAuth` that protects
every route unless it is listed in `public()`.

## Tables that need an `org_id`

17 owned tables: `clients`, `projects`, `invoices`, `invoice_lines`,
`time_entries`, `payments`, `categories`, `vendors`, `recurring_rules`,
`expenses`, `receipts`, `recurring_runs`, `trips`, `mileage_rates`,
`other_income`, `business_settings`, `api_tokens`, plus `sessions` (current
org).

Not owned: `users`. New: `orgs`, `memberships (user_id, org_id, role)`.

Recommendation: put `org_id` on every owned table, including children
(`invoice_lines`, `payments`, `receipts`, `recurring_runs`). Joining through a
parent to find the org is how a missed filter happens.

Constraints that must change to include the org:

- `invoices.number UNIQUE` becomes `UNIQUE (org_id, number)`.
- `business_settings`: drop `singleton`; `UNIQUE (org_id)`.
- `time_entries_one_running`: one running timer per org (or per user, decide).
- `mileage_rates.effective_from UNIQUE`: per org.
- All `UNIQUE (source, external_id)`: add `org_id` first.
- Add `org_id` to every existing index that is used by an org-filtered query.

## Code that must change

Counted in `internal/` and `cmd/`, excluding tests and old worktrees:

- About 191 SQL statements in about 30 files, plain `database/sql` with pgx.
  Each one needs an org predicate or an org column on insert.
- Updates and deletes by id alone, with no ownership check, for example
  `expenses.go` (`DELETE FROM expenses WHERE id = $1`), `categories.go`,
  `recurring.go`, `timetracking/entries.go`, `mileage/rates.go`,
  `invoicing/invoicing.go` (invoice and line deletes). In a multi-tenant
  system each of these is a cross-tenant hole until it carries the org.
- 17 controllers in `internal/server/controllers/`, all reading
  `c.UserContext()`.
- `internal/mcp` (read, write, admin tools) and `internal/server/mcp.go`
  (bearer token lookup).
- `internal/reports` (SQL heavy: P&L, outstanding, Schedule C export).
- `internal/importer/freshbooks` and `cmd/import`: one-off tool; keep it
  single-org by giving it an `--org` flag.

## Design choices (with a recommendation each)

1. **Carry the org in `context.Context`.** `orgctx.With(ctx, id)` and
   `orgctx.From(ctx)` which returns an error when missing. Domain packages
   already take `ctx` first, so signatures barely change. Failing closed when
   the org is missing is the point. Recommended.
2. **Explicit `org_id = $n` in every query, plus a lint test.** A Go test that
   walks the AST, finds every SQL string literal that mentions an owned table
   and fails if it has no `org_id`. Cheap, and catches new queries later.
   Recommended.
3. **Row-level security: defer, maybe later.** Strong in theory, awkward here:
   the code uses a shared `*sql.DB` pool, so `SET app.org_id` is unsafe unless
   every call runs in a transaction that sets it with `set_config(..., true)`.
   It also needs `FORCE ROW LEVEL SECURITY` or a separate non-owner database
   role, because table owners bypass RLS (UNVERIFIED: which role the app
   connects as; check `docs/deploy.md` step 1). Revisit after the explicit
   predicates are in and tested.
4. **Composite foreign keys** (`(org_id, client_id)` to `clients (org_id, id)`)
   so a row can never point at another org's parent. Worth it for the main
   links (invoice to client, time to client/project, expense to
   vendor/category/client). Can be a second migration after the first works.
5. **Org per session.** `sessions.org_id` set at login (the user's only
   membership, or a switcher later). `RequireAuth` puts the org next to the
   user in `Locals`. Roles: `owner` and `member` first; `member` cannot touch
   settings, tokens or users.
6. **MCP tokens belong to one org.** `api_tokens.org_id`, and the middleware
   puts the org into the context next to `WithWrite`. A token can never see
   another org.
7. **No public signup.** Creating an org or adding a user stays a command
   (`createuser` gains `--org`; add `createorg`). A UI for invites can wait.
8. **Jobs loop over orgs.** The recurring-expense job sets the org context per
   rule's org. Backup stays whole-database; it now holds every org's data, so
   note that in `deploy.md` and `PRIVATE.md`.
9. **Settings and invoice numbers are per org.** Create the settings row when
   the org is created. The existing forward-only invoice-number rule stays.
10. **Mail:** the invoice sender uses the org's business email as reply-to;
    the from address stays the one configured for the deployment. UNVERIFIED:
    how `internal/mail` picks the from address.

## Migration shape (new migration `00003`, reversible)

1. Create `orgs`, `memberships`.
2. Insert one org (the current business) and a membership for every existing
   user.
3. Add `org_id uuid` nullable to every owned table, backfill with that org,
   then `SET NOT NULL`, add foreign keys and the changed unique indexes.
4. Add `sessions.org_id` (backfill from the user's membership).
5. Down migration drops the new columns and restores the old constraints. Test
   both directions against a restored copy of a real backup. Check row counts
   and one P&L and outstanding total before and after.

## The cheaper option, for comparison

Run a second copy of the app for the second business: its own database,
container and subdomain.

- **Zero code change, zero leak risk.** Separate books also match how a
  separate legal entity needs them.
- **A partner login already works:** `createuser` with a second email gives
  that person full access to that instance (UNVERIFIED by running it, from
  reading `UpsertUser` and `Authenticate`). It has no roles, which is fine for
  two people who trust each other.
- **Cost:** another container and database to back up and upgrade, no combined
  view across businesses, and one deploy per business.

## Recommendation

For one partnership, use the second copy. It is days of work saved and no
risk of one business reading another's books. Build multi-tenancy only if there
will be three or more orgs, or the plan is to host this for other people. If it
does get built, the order is: tests, migration, queries, auth, MCP, UI.

## Test plan (before any query changes)

- A cross-tenant test per controller route and per MCP tool: sign in as org A,
  request org B's record by id, expect 404 or an empty result. For writes and
  deletes, check the row is unchanged afterwards.
- The SQL lint test from choice 2.
- A schema test: every table except `users`, `orgs`, `memberships` has
  `org_id NOT NULL`, and no unique index on an owned table lacks `org_id`.
- Migration test: restore a backup, migrate up and down, compare counts and
  report totals.
- Prove each test can fail: remove one org predicate on purpose and confirm
  red.

## Risks

- A missed predicate leaks data. The lint and cross-tenant tests are the
  defense; RLS is the later second layer.
- Reports and the Schedule C export aggregate across tables; each join needs
  the org on both sides.
- The public repo means tests and fixtures must use made-up data.
- The `DECISIONS.md` line "No multi-user" must be superseded with a new
  decision, not rewritten.

## Open questions for the owner

- Is the second copy enough for the Eric and Jake cases? (Recommended: yes.)
- Per-user or per-org running timer?
- Does a partner need a role that cannot see settings or tokens?

## Tenancy rules (written 2026-12-22; copy into `AGENTS.md` when the build starts)

Docs do not prevent mistakes, tests do. These rules are enforced by the lint and
schema tests below; if a rule and a test disagree, fix the test only with the
owner's say-so.

1. Every owned table has `org_id uuid NOT NULL`. A new table is either owned
   (add it to the schema test's list) or on the short "global" list
   (`users`, `orgs`, `memberships`). There is no third kind.
2. Every SQL statement touching an owned table filters or inserts `org_id`:
   `SELECT`, `UPDATE`, `DELETE`, joins on both sides, subselects, `COUNT`s, and
   report queries. The only exceptions are named in the lint test: migrations,
   whole-database backup, and the job that lists orgs.
3. The org comes from the session or the API token, through the context. Never
   from a form field, query string, URL, JSON body or header the client sets.
4. Look up by id AND org: `WHERE id = $1 AND org_id = $2`. A miss is a 404,
   never 403, so ids in other orgs look like they do not exist.
5. A child row (line, payment, receipt, note, reminder) takes its org from its
   parent when inserted, and the insert fails if the two differ.
6. `orgctx.From(ctx)` errors when the org is missing. Never default to a
   "first org" or a "current org" global. Fail closed.
7. A new route, MCP tool or job ships with a cross-tenant test in the same
   change: log in as org A, touch org B's record by id, expect 404 or no rows,
   and check B's row is unchanged. Use two orgs in every test fixture.
8. Unique constraints and indexes on owned tables start with `org_id`.
9. Jobs loop over orgs and set the org in the context for each. Nothing reads
   across orgs except backup.
10. Errors, logs and exports never include another org's data or ids.
11. When unsure whether something is per-org, treat it as per-org and ask.
12. Enforced by: the SQL lint test (every owned-table statement mentions
    `org_id`), the schema test (every owned table has `org_id NOT NULL`, no
    unique index lacks it), and the cross-tenant tests. All three run in
    `make test` and CI.
