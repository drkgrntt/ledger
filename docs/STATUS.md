# Status

Start here. Update at every checkpoint and before stopping. Server, security and real-data
notes go in `docs/PRIVATE.md` (gitignored).

## Now

Built and deployed. Moving off FreshBooks is in progress.

## OAuth sign-in for MCP connectors (not committed, not deployed, migration 00011)

Claude and ChatGPT can connect by signing in, through appkit's `oauth` package. Needs appkit v0.9.0 in `go.mod`, which is not tagged yet, so it does not build without a `go.work` until then. Not tried with a real Claude or ChatGPT client.

## Organization section (2026-12-31, not committed, not deployed, no migration)

Settings has an owner-only Organization section: rename the org (`POST /settings/organization`, org from the session, demo org refused) and the Members link (`/settings/members`). The business name on invoice emails and PDFs is a separate setting (`business_settings.name`) and does not change.

## Paid by on expenses (2026-12-31, not committed, not deployed)

Optional "Paid by" and "Paid back on" on an expense, with an "Owed to" line per person on the expenses page. Hidden in a one-member org. Migration `00008_expense_paid_by.sql`, so back up before deploying. Plan: `docs/paid-by-plan.md`. Tests: `internal/expenses/payers_test.go`, `internal/server/paid_by_test.go`.

## Design pass (branch `design`, 2026-12-30, not committed, not deployed)

Styles and layout only, matching pipeline with a green accent: one-row header (menu below 72rem, was 48rem), lists in ruled panels, one primary button per page, and the dashboard's stat cards replaced by a month/year statement plus a "Still to collect" list. No routes or migrations. The PWA icons still use the old teal.

## Form defaults and browser timezone (branch `ux-pass`, 2026-12-30, not committed, not deployed)

New records preselect the only client or category, create forms focus their main field, a saved time entry or expense from another month or year lands on a list showing it, and archiving a project asks first. Web requests use the browser's timezone (`tz` cookie, `static/js/tz.js`); `middleware.BrowserZone` puts it in the context and `dates.LocationOr` reads it. No migration. Tests: `internal/server/ux_defaults_test.go`, `timezone_test.go`.

## Feedback link (merged and deployed 2026-12-30)

`GET /feedback` sends a signed-in user to the desk app with their email sealed in a short-lived token. Hidden and 404 unless `DESK_URL`, `DESK_PROJECT_ID` and `DESK_SECRET` are all set. No migration. Tests: `internal/server/feedback_test.go`.

## Request access (merged and deployed 2026-12-30)

Signed-out "Request access" page at `/request-access`, shown only when `ACCESS_FORM_URL` is an https URL. The form posts to that external service; the app stores nothing and adds no POST route. Only that page's CSP allows the form origin. Tests: `internal/server/request_access_test.go`. The public-route list in `internal/server/middleware/auth.go` and the allowlist in `server_test.go` now include `/request-access`.

## Multi-tenant build (branch `multi-tenant`, not merged, not deployed)

Plan: `docs/multi-tenant-plan.md`. Done on the branch: migrations 00003 to 00006 (orgs, memberships, `org_id`, backfill into one "Personal" org, `NOT NULL` and org-leading indexes, same-org foreign keys), `internal/orgctx`, every query scoped by org, org-aware sessions and API tokens, org switcher, owner-only business profile, tokens and export, per-user running timer, per-org invoice numbers and settings, per-org export and recurring-expense job, `createorg` and the new `createuser`, `cmd/import -org`. Tests: schema, SQL lint, cross-tenant routes and MCP, org switching, owner gate, migration up and down with data.

Before deploy: the owner decides to merge and deploy; the migration runs on startup against production data, so take a backup first, check the org and membership counts and a P&L total after, and restore a real backup through the migrations first.

## Members screen (branch `members-screen`, 2026-12-27, not merged, not deployed)

`/settings/members`, owner-only: list (email, role, joined), change role, remove, with a help box showing the `createuser` command for this org. No self-change, a person from another org is a 404, and removal takes effect on the next request (sessions move to the person's other org or end). Tests: `internal/server/members_test.go`, new routes in the cross-tenant list. Known edges: see the token makers section below for what removal now revokes. Ran the whole multi-tenant build against a throwaway Postgres 13 at 375, 768 and 1280 px.

## Token makers and removal cleanup (branch `token-creator`, 2026-12-27, from `members-screen`, not merged, not deployed)

Migration 00007 adds `api_tokens.created_by_user_id` (nullable, SET NULL). New tokens record the signed-in owner; the tokens page has a "Created by" column ("unknown" for older ones). Removing a member (screen or `createuser -remove`, one service path) now also revokes the tokens they made in that org and stops their running timer, in the same transaction; tokens with no maker, role changes and other orgs are untouched. `createuser -remove` asks for no password, refuses the last owner and non-members, and cannot be combined with `-reset`, `-join` or `-role`. Docs updated (README, deploy, plan, decisions). Before deploy: migration only adds a nullable column and index. Older tokens still need a manual revoke if a leaver might know one.

## Next

- [ ] Spot-check old invoices, PDFs and reports
- [x] Cut over 2026-12-21: FreshBooks cancelled, 2026-12-20 import is final, import lock
      (`business_settings.cutover_at`) set.
- [ ] Confirm the assumptions table in PLAN.md and the choices below
- [ ] Confirm a nightly backup restores
- [x] MCP `update_expense` (branch `mcp-update-expense`, 2026-12-21, not merged or deployed): changes only the
      given fields, cannot delete. Deploy it before relying on it from Claude.

## Choices to confirm (current behavior)

- Sent invoices can't be edited, only voided. Voiding needs payments deleted first.
- Imported invoices are read-only apart from payments, void and emailing sent ones.
- Resending an invoice overwrites the sent date.
- Other income (money not tied to an invoice) is in the `other_income` table and counts as income in the P&L, monthly totals and dashboard. There is no screen to add it by hand yet.
- Imported invoices are `sent` with the invoice date as the sent date (the API has no sent date).
- Imported recurring rules stay inactive until after the final import. 2 internal time entries are not imported.
- P&L income includes sales tax, and counts payments on imported void invoices.
- "Invoiced" figures count sent invoices only.
- Resuming a paused recurring rule creates every charge missed while paused.
- A new recurring rule creates its first expense at the next daily run or restart, not on save.
- Projects can be archived but not unarchived.
- The time page's unbilled amount rounds per entry, invoices per line, so they can differ by cents.

## Checkpoints

- [x] 0 Probe FreshBooks (answers in docs/freshbooks.md)
- [x] 1 Foundation
- [x] 2 Core
- [ ] 3 Import and email (both built; imported and reconciled)
- [ ] 4 Reports (built; matching FreshBooks needs the exports)
- [x] 5 MCP (tried from Claude Code against a throwaway database)
- [ ] 6 Deploy (live; restore to repeat on a newer backup)

## Kickoff prompt

> Read AGENTS.md, docs/STATUS.md and docs/PLAN.md, then continue from the next unchecked checkpoint. Use subagents as the plan describes. You may `git init` and commit locally. Don't push, deploy or touch production. If something needs me, note it in STATUS.md, carry on with work that isn't blocked, and stop only when nothing is left. Keep docs current.

## Log

- 2026-12-19: plan written.
- 2026-12-19: schema and foundation built.
- 2026-12-19: core, email, backups, reports and MCP built; security review found nothing critical or high.
- 2026-12-19: deployed.
- 2026-12-20: phone layout fixes and home screen install (manifest only, no offline). Deploy approved 2026-12-20.
- 2026-12-20: static links carry a content hash (`asset()` in views), so Cloudflare can cache them.
- 2026-12-20: phones get a top-right menu (below 48rem) in place of the nav bar.
