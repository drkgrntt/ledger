# AGENTS.md

A single-user replacement for FreshBooks: time, clients, invoices, expenses, mileage, reports.

- Where we are: `docs/STATUS.md` (read first, update before stopping)
- What to build: `docs/PLAN.md`
- Why: `docs/DECISIONS.md`
- Private notes, if present: `docs/PRIVATE.md`
- This repo is public. Tracked files use `example.com` placeholders; the real domain lives in `docs/PRIVATE.md`.

## Rules that always apply

- Money is integer cents. Never floats.
- SQL and business rules live in `internal/<domain>`, not controllers or MCP tools.
- Every new route requires auth.
- Imports are idempotent and dry-run by default.
- Server, security and real-data notes go in `docs/PRIVATE.md`, never in tracked files.
- Never commit `.env`, FreshBooks exports or receipts. The importer handles real financial data.
- Don't add features or dependencies outside the plan without asking.
