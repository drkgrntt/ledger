# Status

Start here. Update at every checkpoint and before stopping. Server, security and real-data
notes go in `docs/PRIVATE.md` (gitignored).

## Now

Built and deployed. Moving off FreshBooks is in progress.

## Next

- [ ] Spot-check old invoices, PDFs and reports
- [x] Cut over 2026-12-21: FreshBooks cancelled, 2026-12-20 import is final, import lock
      (`business_settings.cutover_at`) set.
- [ ] Confirm the assumptions table in PLAN.md and the choices below
- [ ] Confirm a nightly backup restores
- [ ] Later (not before cutover): MCP `update_expense`, so a wrong amount can be fixed without the
      site. Change only the given fields, like `update_recurring_rule` (`expenses.Update` replaces
      every field, so read the expense first). No delete. Add tests for unknown id, bad amount and
      omitted fields keeping their values.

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
