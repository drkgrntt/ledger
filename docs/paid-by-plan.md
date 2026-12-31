# Plan: optional "paid by" on expenses

Status: built 2026-12-31, not committed or deployed. Deploy needs a backup first
(migration 00008).

For a business with more than one member, where someone sometimes pays out of
their own pocket until the business pays for itself. It is optional and should
stay out of the way once it isn't needed.

## Behavior

- The expense form gets a "Paid by" list: **The business** (default) or a member.
- The list shows only when the org has more than one member, or when the expense
  already has a person set. A one-person org sees no change.
- An expense paid by a person has a "Paid back on" date, empty until paid back.
- The expenses page shows one line per person who is owed: "Owed to X: $Y".
  It covers all dates, not just the filtered range. Nothing shows at zero.
- Refunds (negative amounts) lower what is owed.

## Data

New migration (next free number), both columns nullable, no backfill:

- `expenses.paid_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL`
- `expenses.paid_back_on date`
- No check constraint tying the two: `SET NULL` on a paid-back row would break
  it. `save` enforces that a paid-back date needs a person.
- Partial index for the owed total:
  `(org_id, paid_by_user_id) WHERE paid_by_user_id IS NOT NULL AND paid_back_on IS NULL`

## Code

- `internal/expenses/expenses.go`: add both fields to `Expense` and `Input`, the
  select, insert and update. `save` rejects a person who is not a member of the
  org in context. Keep an already-saved person valid after they are removed, so
  old expenses can still be edited. Add `Owed(ctx, db)`.
- `internal/server/controllers/expenses.controller.go` and
  `internal/views/expenses.templ`: the two inputs and the owed lines.
- `internal/mcp`: show both in `search_expenses`. `update_expense` must keep the
  current values when they are not given. Setting them over MCP can wait.
- `internal/reports/export.go`: add both columns to the expenses export.

## Tests (write first)

- Saving with a member, with nobody, and with a person from another org (rejected).
- Cross-tenant: owed totals never include another org's expenses.
- Owed: unpaid counts, paid back doesn't, a refund subtracts.
- Editing an expense whose payer was removed keeps the payer.
- One-member org: the form has no "Paid by" field.
- MCP update that omits the fields leaves them unchanged.

## Not included

- Recurring charges (they keep "The business").
- A payback ledger, partial paybacks, or profit splits.

## Size and shipping

Medium, about ten files. It needs a migration, so back up the database before
the deploy.
