# Decisions and why

Add new ones at the bottom. Don't rewrite old ones, supersede them.

| Decision | Why | Cost accepted |
|---|---|---|
| Build instead of switching tools | Small slice needed, saves the subscription, full control of data | We own correctness and backups |
| Keep templ over `html/template` | Template mistakes fail the build, which matters with agent-written code. The build step is already automated | Generate step stays |
| Follow Resonance for data access (pgx, plain SQL, goose) | Newer convention, explicit queries, reports are SQL-heavy | More boilerplate than GORM |
| Domain packages shared by web and MCP | One place for money rules | Slightly more structure up front |
| Money as integer cents | No floating point errors | Conversion at the edges |
| Keep imported totals as-is | History is a record. Recalculating could disagree with what was billed and filed | Old and new rounding may differ |
| Store raw source JSON | Fields we skip stay recoverable after FreshBooks is gone | Some storage |
| Receipts in Postgres | One `pg_dump` backs up everything, volume is low | Larger dumps, move to R2 if it grows |
| Recurring rules, no bank feed | Automated expenses are recurring charges. A feed adds cost and sensitive access | One-off expenses are entered by hand or MCP |
| No signup, one account made by command | One user, smaller attack surface | No multi-user. Superseded 2026-12-24 by the multi-tenant rows below |
| Public subdomain with login, not tailnet only | Usable from any device | Must harden auth |
| MCP with bearer token, no OAuth | Enough for Claude Code | claude.ai connectors would need OAuth later |
| MCP cannot delete or send; it can void and change settings (2026-12-20) | Deletes and emails are hard to undo; the owner wants the rest from Claude | Business email and payment instructions stay web-only, so a tricked model cannot redirect money |
| Schema written in full during foundation | Parallel agents can't collide on migrations | Some early guesses get revised |
| Server-rendered SVG charts | No chart library | Less interactivity |
| Email the invoice PDF as an attachment, no view link | No unauthenticated client page to secure | No way to see whether a client opened it |
| Invoice PDFs with `codeberg.org/go-pdf/fpdf`, DejaVu font embedded | Pure Go, and non-Latin client names render | About 1.3 MB in the binary; no CJK or emoji |
| Only drafts are editable | A sent invoice stays what the client received | Fixing a typo means void and reissue |
| Runtime image is `postgres:17-alpine` | `pg_dump` and `pg_restore` match the server's version | Bump it whenever the server's major version changes, or nightly backups fail |
| MCP over stateless JSON, SDK localhost check off | Works through Fiber and nginx; bearer token and Origin check guard it | No server-pushed messages |
| Separate `other_income` table | Money received without an invoice (FreshBooks has it) is still income for tax prep, and forcing it onto a fake invoice would distort invoice lists | Another table to report on; no entry screen yet |
| Import reads the API into files, then maps offline, dry run by default | The API is read once, mapping is testable, and a dry run in a rolled-back transaction shows constraint errors before anything is written | Two steps (`fetch`, `run`) |
| Imported deleted and archived clients are kept, as archived | Their invoices must have a client | Archived clients to ignore |
| Multi-tenant: every owned table has `org_id`, org carried in the context, explicit `org_id` in every query, enforced by tests | Let other people (a partner, a client) use the app without seeing each other's books. Row-level security can come later | Every new query and table must follow the rules in AGENTS.md. Tests are the guard |
| Many orgs per user, switch from the top bar. Roles `owner` and `member`, equal access to records | The owner works in a personal org and in shared ones (for example with a partner) | Only an owner may change the business profile, tokens and members. Member management has no screen yet, it is `createuser -join` |
| A session holds its current org; an API token belongs to one org | The org always comes from the server, never from a request | A token cannot be moved between orgs |
| Separate logins in pipeline and ledger | Shared auth is a bigger change and joins the two apps | Two passwords. The org ids in the two apps are not linked |
| The running timer is per person | Two people in one org each track their own time | Stop and discard act only on your own timer |
| Time logged over MCP is credited to the token's maker, else the org's oldest owner (2026-12-31) | Two people log time in one org; time entries need a person | A token shared between people credits its maker, not who ran Claude |
| Per-org invoice numbers and business profile (`UNIQUE (org_id)` replaces the singleton) | Each org keeps its own books | Two orgs can both have invoice 0000001 |
| Composite foreign keys `(org_id, parent_id)` | A row cannot point at another org's record even if the code forgets to check | Tables carry a unique `(org_id, id)` index. Three links stay plain foreign keys, because Postgres 13 cannot `SET NULL` one column of a composite key; the code checks their org |
| `createuser` only creates; `-join` and `-reset` are separate flags | The old command overwrote the one account, which would overwrite anyone's | A reset signs that account out, but leaves the org's API tokens |
| Failed logins: 10 an hour per address and account, 100 per account from anywhere, no cap across accounts | Someone who knows an email cannot lock the owner out from another address, and one flood cannot block every login | An attacker with many addresses can still lock one account out for an hour |
| An org keeps at least one owner (`AddMember` refuses to demote the last); export is owner-only | imports, and MCP tokens with no known maker, act as the oldest owner; the export holds member emails and token names | Fixing a mistaken last owner needs a second owner first |
| Members screen: owner-only list, role change, remove (2026-12-27). Adding stays on `createuser`; no invites or email | Invitations and password setting are a product decision. Equal access stays the default | An owner cannot change or remove themselves there (use the command line). Removing someone moves their sessions to another of their orgs, or signs them out. API tokens belong to the org and do not record who made them, so removal revokes none: if a leaver saw a token, revoke it on the tokens page |
| Tokens record their maker; removing a member revokes the tokens they made in that org and stops their running timer (2026-12-27). `createuser -remove` is the same removal (supersedes the token note above) | A leaver should not keep a working token they made. One service method means the screen and the command behave alike | Tokens made before this have no recorded maker ("unknown") and a removal does not revoke them: an owner revokes those by hand. A role change to member revokes nothing. A removed person's account is never deleted; with no other org it exists but cannot sign in |
