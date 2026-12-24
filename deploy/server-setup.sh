#!/usr/bin/env bash
# First-time setup on the server: database, app, account, nginx and TLS.
# Safe to run again. Usage: sudo deploy/server-setup.sh you@example.com
set -euo pipefail

cd "$(dirname "$0")/.."
email="${1:?usage: sudo deploy/server-setup.sh you@example.com}"
[ "$(id -u)" -eq 0 ] || { echo "Run with sudo." >&2; exit 1; }
[ -f .env ] || { echo "Missing .env" >&2; exit 1; }

site=ledger.example.com
pw="$(sed -n 's/^DB_PASSWORD=//p' .env)"
[[ "$pw" =~ ^[A-Za-z0-9]+$ ]] || { echo "DB_PASSWORD must be letters and digits." >&2; exit 1; }

echo "== Database"
as_postgres() { (cd /tmp && sudo -u postgres "$@"); }
if [ -z "$(as_postgres psql -tAc "SELECT 1 FROM pg_roles WHERE rolname = 'ledger'")" ]; then
  # On stdin, so the password is not in the process list.
  echo "CREATE ROLE ledger LOGIN PASSWORD '$pw';" | as_postgres psql -q -v ON_ERROR_STOP=1
fi
if [ -z "$(as_postgres psql -tAc "SELECT 1 FROM pg_database WHERE datname = 'ledger'")" ]; then
  as_postgres createdb --owner ledger ledger
fi

echo "== App"
docker compose up -d --build
port="$(sed -n 's/^PORT=//p' .env)"
for _ in $(seq 30); do
  curl -fs -o /dev/null "http://127.0.0.1:$port/health" && break
  sleep 2
done
curl -fs -o /dev/null "http://127.0.0.1:$port/health" || { docker compose logs --tail 40 web; exit 1; }

echo "== Org and account"
if [ -z "$(as_postgres psql -d ledger -tAc "SELECT 1 FROM users LIMIT 1")" ]; then
  # createorg prints the new org's id and nothing else on stdout.
  org="$(docker compose run --rm -T --entrypoint ./createorg web -name "Personal")"
  echo "Choose a password for $email"
  docker compose run --rm --entrypoint ./createuser web -email "$email" -org "$org" -role owner
else
  echo "An account exists. To add people: createorg, then createuser -org <id> (see README)."
fi

echo "== nginx and TLS"
# Once certbot has edited the site file, leave it alone.
if [ ! -e "/etc/nginx/sites-available/$site" ]; then
  cp deploy/nginx.conf "/etc/nginx/sites-available/$site"
fi
ln -sfn "/etc/nginx/sites-available/$site" "/etc/nginx/sites-enabled/$site"
nginx -t
systemctl reload nginx
certbot --nginx -d "$site" --redirect

echo "Done: https://$site"
