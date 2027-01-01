# ledger

A multi-tenant replacement for FreshBooks. Plan and status are in `docs/`.

## Setup

Needs Go 1.26, `templ` v0.3.977 and Docker.

```sh
cp .env.example .env    # then set DB_PASSWORD
make docker-run         # local Postgres 17
org=$(go run ./cmd/createorg -name "Personal")     # prints the org's id
go run ./cmd/createuser -email you@example.com -org "$org" -role owner   # prompts for a password
make run                # http://localhost:8080
```

## Commands

| Command | Does |
|---|---|
| `make` | build and test |
| `make test` | generate, vet, test (needs Docker) |
| `make run` / `make watch` | run, or run with live reload (`air`) |
| `make docker-run` / `docker-down` | start or stop the dev database |

There is no signup. Everything belongs to an org, and a person can be in several
(the menu in the top bar switches between them):

```sh
go run ./cmd/createorg -name "Me and Jake"                  # prints the id
go run ./cmd/createuser -email jake@example.com -org <id>   # new account, asks for a password
go run ./cmd/createuser -email you@example.com -org <id> -join   # existing account joins
go run ./cmd/createuser -email jake@example.com -reset      # new password; signs that account out
go run ./cmd/createuser -email jake@example.com -org <id> -remove   # takes the account out of the org
```

`createuser` refuses an email that already has an account unless you pass `-join`
or `-reset`. In Docker, run `./createorg` and `./createuser` the same way:
`docker compose run --rm --entrypoint ./createuser web -email you@example.com -org <id>`.
An owner sees, changes the role of, and removes members at Settings > Members.

`-remove` does the same as the Remove button (one code path): the account leaves the
org, the API tokens it made there are revoked, a timer it left running there is
stopped, and its sessions move to another org it is in. It asks for no password, and
cannot be combined with `-reset`, `-join` or `-role`. It refuses to remove an org's
last owner, and says so if the account is not in the org. The account is never
deleted: with no other org it stays but cannot sign in (`-join` brings it back).
Tokens made before makers were recorded show "unknown" on the tokens page and are not
revoked by a removal: revoke those by hand.

The FreshBooks importer needs the org: `go run ./cmd/import -org <id> ...`. Time
logged by an API token is credited to whoever made the token; if they are unknown or
no longer in the org, to its oldest owner.

## Env vars

| Name | Meaning |
|---|---|
| `APP_ENV` | `local` for http; anything else sets Secure cookies and HSTS |
| `PORT` | listens on `127.0.0.1:PORT`, behind nginx |
| `APP_BASE_URL` | scheme and host that writes must come from |
| `DB_HOST` `DB_PORT` `DB_DATABASE` `DB_USERNAME` `DB_PASSWORD` | Postgres |
| `MG_DOMAIN` `MG_KEY` `MG_FROM` | Mailgun; all three, or email is off |
| `MG_API_BASE` | optional, includes `/v3` |
| `OWNER_EMAIL` | told about failed backups |
| `R2_ACCOUNT_ID` `R2_ACCESS_KEY_ID` `R2_SECRET_ACCESS_KEY` `R2_BUCKET` | nightly backups, `APP_ENV=production` only |

Deploy steps and the restore test: [docs/deploy.md](docs/deploy.md). CI runs the tests and `govulncheck ./...`.

nginx must **overwrite** the header (`proxy_set_header X-Real-IP $remote_addr;`). The login
rate limit keys on it, so a client-supplied value would bypass the limit.

## MCP

To connect Claude or ChatGPT, add a custom connector with your organization's own address, shown under Settings: `https://<your host>/mcp/o/<org id>`. Each organization has its own, so you can add one connector per organization; name each after it. It sends you to the app to log in and approve it; tick "Allow changes" there to let it write. Only an org owner can connect one, and it reaches that organization only. The plain `/mcp` address still works; there the organization is picked on the consent page. Connected apps are listed, and disconnected, under Settings. This needs HTTPS and `APP_BASE_URL` set to the public address.

Claude Code (and other MCP clients) can read, add and change records at `/mcp`,
including voiding invoices and changing business settings. API tokens, the
account, the business email and payment instructions are web-only.

1. Make a token under Settings, API tokens. It is shown once. Tick "Allow changes" only if
   the client should write.
2. Add the server:

```sh
claude mcp add --transport http ledger https://books.example.com/mcp \
  --header "Authorization: Bearer ledger_YOUR_TOKEN"
```

Locally use `http://localhost:8080/mcp`. No tool can delete or send anything, and a
read-only token is not offered the write tools.

## Conventions for feature work

**Where code goes**

- `internal/<domain>`: all SQL and business rules. A `Store` with `New(db)`.
- `internal/server/controllers/<section>.controller.go`: parse, call the domain, render. No SQL.
- `internal/views/<section>.templ`: one package, so prefix names with the section.
- `web/static/css/<section>.css`: already linked. Styles ledger's pages share are in `app.css`, served with appkit's `ui/base.css` in front of it (the rules all the apps share).
- Replace your section's placeholder files; don't edit shared ones.

**Controllers and jobs** register themselves in `init()`:

```go
func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/clients/:id", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id") // bad UUID is a 404
			...
			return Render(c, views.ClientShow(client))
		})
	})
}
```

- Every route requires login automatically. Public paths are listed in `middleware/auth.go`;
  `/mcp` is one and checks a bearer token itself (`server/mcp.go`).
- A job is `jobs.Register(jobs.Job{Name, Schedule, RunOnStartup, Run})` and must be safe to run twice.
- Routing is strict and case-sensitive: `/clients` and `/clients/` differ.

**Pages**

- Plain form POST, then redirect with 303. htmx only where it helps.
- No inline `<script>`, `style=` or `onclick`: the CSP blocks them. Put JS in `web/static/js`.
- Components: `Layout`, `PageHeader`, `FormField`, `ErrorMessage`, `EmptyState`, `TableWrap`.

**Money and dates**

- Money is `int64` cents. Use `money.Parse`, `Format`, `Mul`, `Percent`. Never floats.
- Read `numeric` columns (quantity, rate, miles) into strings.
- Calendar dates are `dates.Date`; it scans and saves directly. The zero value is NULL.
- "Today" is `dates.Today(d.Now(), loc)` with `loc` from `d.Settings.Location(ctx)`.

**Errors**

- Domain code returns `apperr.Invalid("message for the user")` or `apperr.ErrNotFound`. Wrap the rest with `%w`.
- On a form, `if msg, ok := apperr.Message(err); ok`: set status 422 and re-render with `msg`.
- Otherwise return the error: 404, 422 or a logged generic 500.

**Tests**

- `testutil.NewDB(t)` gives a fresh migrated database. Safe with `t.Parallel()`.
- HTTP tests: see `internal/server/server_test.go` (sends `Origin`, sets the cookie).
- Schema changes go through the main session.
