#!/bin/sh
# Clears the demo account and seeds it again (scripts/demo-seed.sql), using the
# database settings in .env. Run it on the server.
#
#   scripts/demo-reset.sh            reset now
#   scripts/demo-reset.sh install    also reset every night, from your crontab
#
# The first time, give the account a password (it has none until you do):
#
#   docker compose exec web ./createuser -reset -email demo@example.com
set -eu
cd "$(dirname "$0")/.."

setting() {
    grep -m1 "^$1=" .env | cut -d= -f2- | sed "s/^[\"']//; s/[\"']\$//"
}

PGPASSWORD="$(setting DB_PASSWORD)" psql -q -X -v ON_ERROR_STOP=1 \
    -h "$(setting DB_HOST)" -p "$(setting DB_PORT)" \
    -U "$(setting DB_USERNAME)" -d "$(setting DB_DATABASE)" \
    -f scripts/demo-seed.sql
echo "$(date '+%F %T') demo reset: $PWD"

if [ "${1:-}" = install ]; then
    job="$PWD/scripts/demo-reset.sh"
    line="15 3 * * * $job >> $HOME/demo-reset-$(basename "$PWD").log 2>&1"
    { crontab -l 2>/dev/null | grep -vF "$job" || true; echo "$line"; } | crontab -
    echo "Added to crontab: $line"
fi
