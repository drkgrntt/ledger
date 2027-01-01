# Deploy (checkpoint 6)

Needs the user's go-ahead. Runs on `debian`: Docker Compose with host networking, native
Postgres 17 and nginx.

## Before

- A DNS record for `ledger.example.com` pointing at the server.
- A Mailgun sending domain and API key.
- A private Cloudflare R2 bucket and an API token limited to it (Object Read & Write).
- Port 8090 free on the server (`ss -ltn`). If not, change `PORT` and `deploy/nginx.conf`.

First deploy: after the code and `.env` are on the server, `sudo deploy/server-setup.sh you@example.com`
does steps 1, 3 and 4.

## 1. Database

```sh
sudo -u postgres createuser --pwprompt ledger
sudo -u postgres createdb --owner ledger ledger
```

Migrations run when the app starts.

## 2. Code and env

Copy the repo to the server, then `cp .env.example .env`, `chmod 600 .env` and set:

| Name | Value |
|---|---|
| `APP_ENV` | `production` (backups run only with exactly this) |
| `PORT` | `8090` |
| `APP_BASE_URL` | `https://ledger.example.com` |
| `DB_HOST` `DB_PORT` | `localhost` `5432` |
| `DB_DATABASE` `DB_USERNAME` `DB_PASSWORD` | from step 1 |
| `MG_DOMAIN` `MG_KEY` `MG_FROM` | from Mailgun. Also needed for "Forgot password?" and the account email change |
| `MG_API_BASE` | only for an EU domain: `https://api.eu.mailgun.net/v3` |
| `OWNER_EMAIL` | where backup failures go |
| `R2_ACCOUNT_ID` `R2_ACCESS_KEY_ID` `R2_SECRET_ACCESS_KEY` `R2_BUCKET` | from Cloudflare |

## 3. Start and make the org and account

`deploy/server-setup.sh` does this on a first run. By hand, once the app is up (it runs the
migrations on start):

```sh
docker compose up -d --build
docker compose logs -f web      # wait for "listening"
org=$(docker compose run --rm -T --entrypoint ./createorg web -name "Personal")
docker compose run --rm --entrypoint ./createuser web -email you@example.com -org "$org" -role owner
```

To take someone out of an org later, add `-remove` (and no `-role` or password):
`docker compose run --rm --entrypoint ./createuser web -email them@example.com -org "$org" -remove`.
It revokes the API tokens they made in that org, stops a timer they left running, and
refuses to remove the last owner. Their account stays; with no other org they cannot
sign in. Tokens older than migration 00007 have no recorded maker and are not revoked: check
Settings > API tokens.

**Upgrading an existing install to multi-tenant:** migrations 00003 to 00006 run on startup (00007 adds the token maker column, no data change)
and put all existing data in one org named "Personal", with every existing user as owner. Take
a backup first, and ship the migration and the new build together: the old build cannot run
against the new schema. Afterwards check `orgs`, `memberships` and a P&L total.

## 4. nginx and TLS

```sh
sudo cp deploy/nginx.conf /etc/nginx/sites-available/ledger.example.com
sudo ln -s /etc/nginx/sites-available/ledger.example.com /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
sudo certbot --nginx -d ledger.example.com
```

Then in Cloudflare: turn the proxy on (orange cloud) for the record, set SSL/TLS mode to
**Full (strict)**, and turn **Email Address Obfuscation** off (the app's content security
policy blocks the script it injects). The site file reads the visitor's address from
Cloudflare's header; update its ranges if Cloudflare's change.

Keep `proxy_set_header X-Real-IP $remote_addr;` (the login rate limit depends on it) and
`client_max_body_size 12m;` (receipts).

## 5. Check

- `https://ledger.example.com/health` answers, and signing in works.
- In Settings, set the business name, email (replies to invoices go there) and timezone.
- Email yourself a test invoice, then void it.

## 6. Backups and restore test

Backups run nightly at 03:40 business time (the timezone read at startup, so restart after
changing it). Failures are emailed to `OWNER_EMAIL`.

The next morning:

1. `docker compose logs web | grep -i backup` shows `database backed up`.
2. Download the newest `backups/ledger-*.dump` from the R2 dashboard.
3. On a machine with Docker: `scripts/restore-test.sh ledger-YYYYMMDD-HHMMSS.dump`.
4. Compare the row counts with the app, then delete the downloaded file. It holds
   everything.

To prove a restore is exact (rows, money totals, highest invoice number), restore the dump
into a second database next to a source database in a scratch Postgres 17 container that
holds test data, then run `scripts/restore-compare.sh CONTAINER USER SOURCE_DB RESTORED_DB`.
It hashes every row of every table and exits non-zero on any difference. Never point it at
production.

Retention: every backup for 30 days, one a week to 6 months, one a month to 7 years.

## Restoring for real

Stop the app, restore into an empty database, start the app:

```sh
docker compose stop web
sudo -u postgres createdb --owner ledger ledger_restored
PGPASSWORD=... pg_restore -h localhost -U ledger -d ledger_restored --no-owner --exit-on-error FILE
```

`pg_restore` must be version 17 or newer (it refuses a dump from a newer `pg_dump`), and
without `PGPASSWORD` it prompts for the `ledger` password. The restore needs no extra
steps: schema, indexes, triggers and the `goose_db_version` table all come back, so the
app starts without re-running migrations. Check `orgs`, an invoice total and the highest
invoice number per org against the last known values.

Then point `DB_DATABASE` at `ledger_restored` and `docker compose up -d`. On start the app
creates any recurring expenses that came due since the backup.

## Request access (optional)

Set `ACCESS_FORM_URL` to the forms service and `TURNSTILE_SITE_KEY` to its public Turnstile site key. If the service checks for a human and the key is unset, every request is refused.

## Member limit

An owner can invite people until the org has 5, counting pending invites (needs email set up). To raise one org's limit, run this against the app's database:

```sql
UPDATE orgs SET member_limit = 10 WHERE id = '<org id>';
```
