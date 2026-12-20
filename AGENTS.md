# AGENTS.md

A single-user replacement for FreshBooks: time, clients, invoices, expenses, mileage, reports.

- Where we are: `docs/STATUS.md` (read first, update before stopping)
- What to build: `docs/PLAN.md`
- Why: `docs/DECISIONS.md`

## Rules that always apply

- Money is integer cents. Never floats.
- SQL and business rules live in `internal/<domain>`, not controllers or MCP tools.
- Every new route requires auth.
- Imports are idempotent and dry-run by default.
- Never commit `.env`, FreshBooks exports or receipts. The importer handles real financial data.
- Don't add features or dependencies outside the plan without asking.
