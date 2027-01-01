# AGENTS.md

A multi-tenant replacement for FreshBooks: time, clients, invoices, expenses, mileage, reports.

- Where we are: `docs/STATUS.md` (read first, update before stopping)
- What to build: `docs/PLAN.md`
- Why: `docs/DECISIONS.md`
- Private notes, if present: `docs/PRIVATE.md`
- This repo is public. Tracked files use `example.com` placeholders; the real domain lives in `docs/PRIVATE.md`.

## Rules that always apply

- Money is integer cents. Never floats.
- SQL and business rules live in `internal/<domain>`, not controllers or MCP tools.
- Every new route requires auth, except the account recovery paths (`/forgot-password`, `/reset-password`, `/confirm-email`, `/account-link.js`), `/accept-invite`, `/oauth/register`, `/oauth/authorize`, `/oauth/token` and `/.well-known/` (sign-in for MCP connectors) and `/request-access`: a GET-only page, shown only when `ACCESS_FORM_URL` is set, that posts to an external form service and stores nothing. Accounts and orgs are made by command (`createorg`, `createuser`); there is no signup, though an owner can invite into their own org. `/mcp` (and each org's own `/mcp/o/<org id>`) takes an API token or an OAuth access token, each belonging to one org. A person can be in several orgs and switches from the top bar. Roles are `owner` and `member`; only an owner changes the business profile, API tokens and members, or connects an app (`RequireOwner`).
- Imports are idempotent and dry-run by default.
- Server, security and real-data notes go in `docs/PRIVATE.md`, never in tracked files.
- Never commit `.env`, FreshBooks exports or receipts. The importer handles real financial data.
- Don't add features or dependencies outside the plan without asking.

## Tenancy rules

`internal/apperr`, `internal/orgctx`, `internal/database`, the SQL lint and the rate limit, header and origin middleware are thin wrappers over `github.com/drkgrntt/appkit`; change shared behavior there. Password hashing, sign-in, change and reset use its `password` package; ending sessions and the demo refusal stay in `internal/auth`. Forgot password, change email and sign out everywhere are appkit's `account` package, mounted in `controllers/account.controller.go`; they need the Mailgun variables (except sign out everywhere), refuse the demo account, and a trigger on `users` drops pending links when the password or email changes. A web password reset keeps API tokens and says so; confirming a new email needs that account's session. An owner invites people by email with appkit's `invite` package, mounted in `controllers/settings.controller.go` (`/settings/invites`, public `/accept-invite`); it needs the Mailgun variables and refuses the demo account and org. Invitees join as members. An org is capped at `orgs.member_limit` (default 5), pending invites included. Accounts added by command are not capped.

MCP clients can also sign in with OAuth: appkit's `oauth` package, mounted from `controllers/oauth.controller.go` (`/oauth/*`, metadata under `/.well-known/`; only `/oauth/register` and `/oauth/token` skip the origin check). A connection is for one org, and only an owner can make one. Besides `/mcp`, each org has its own address, `/mcp/o/<org id>` (`mcpauth.Mount`; public and origin checks use `mcpauth.IsPath`): it takes only that org's sign-ins and API tokens, and consent for it is fixed to that org. Settings shows the current org's. Disconnect, a new password, sign out everywhere, removing the member and demoting them end it; API tokens are separate and unchanged. The redirect address list is in appkit (`oauth/redirect.go`).

Usage counts: appkit's `usage` package counts signed-in pages (by route pattern) and MCP tool calls per org, user and UTC day in `usage_counts`, kept a year, and the demo is left out (`middleware/usage.go`). An owner reads their org's with the `usage_report` tool. Only a route pattern or a registered tool name is ever stored: never pass it request text. Its age-based prune is the one delete that spans orgs, and it lives in appkit.

Docs do not prevent mistakes, tests do. These are enforced by `internal/database/tenancy_test.go`, `sqllint_test.go` and `internal/server/tenancy_test.go`. If a rule and a test disagree, change the test only with the owner's say-so. Design and history: `docs/multi-tenant-plan.md`.

1. Every owned table has `org_id uuid NOT NULL`. A new table is either owned
   (add it to the schema test's list) or on the short "global" list
   (`users`, `orgs`, `memberships`). There is no third kind.
2. Every SQL statement touching an owned table filters or inserts `org_id`:
   `SELECT`, `UPDATE`, `DELETE`, joins on both sides, subselects, `COUNT`s, and
   report queries. The only exceptions are named in the lint test: migrations,
   whole-database backup, and the job that lists orgs. The lint counts per Go
   string, so a query built from a shared select fragment names the org from
   both sides of each join.
3. The org comes from the session or the API token, through the context. Never
   from a form field, query string, URL, JSON body or header the client sets.
4. Look up by id AND org: `WHERE id = $1 AND org_id = $2`. A miss is a 404,
   never 403, so ids in other orgs look like they do not exist.
5. A child row (line, payment, receipt) takes its org from its parent when
   inserted, and the insert fails if the two differ. Three links are plain
   foreign keys (`time_entries.invoice_line_id`, `expenses.recurring_rule_id`,
   `recurring_runs.expense_id`); the code checks their org.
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
