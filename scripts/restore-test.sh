#!/usr/bin/env bash
# Restores a backup into a throwaway Postgres 13 container and prints the row
# count of every table. Usage: scripts/restore-test.sh FILE
set -euo pipefail

if [[ $# -ne 1 || ! -f $1 || ! -r $1 ]]; then
	echo "usage: $0 FILE (a pg_dump custom-format backup)" >&2
	exit 2
fi

# No network: the data is real and nothing needs to reach this server.
container=$(docker run -d --network none --name "ledger-restore-test-$$-$RANDOM" \
	-e POSTGRES_PASSWORD=restore -e POSTGRES_DB=restore postgres:13-alpine)
# Removes this container and its volume, nothing else.
trap 'docker rm -f -v "$container" >/dev/null' EXIT

# Over TCP, because the image's setup-time server listens only on the socket.
ready=
for _ in $(seq 60); do
	if docker exec "$container" pg_isready -q -h 127.0.0.1 -U postgres -d restore; then
		ready=1
		break
	fi
	sleep 1
done
if [[ -z $ready ]]; then
	echo "postgres did not start" >&2
	exit 1
fi

docker exec -i "$container" pg_restore -U postgres -d restore \
	--no-owner --no-privileges --exit-on-error <"$1"

counts=$(docker exec -i "$container" psql -U postgres -d restore -XAt -F ' ' -v ON_ERROR_STOP=1 <<'SQL'
SELECT format('SELECT %L, count(*) FROM %I.%I', tablename, schemaname, tablename)
FROM pg_tables
WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
ORDER BY schemaname, tablename
\gexec
SQL
)
if [[ -z $counts ]]; then
	echo "restore failed: the backup has no tables" >&2
	exit 1
fi
echo "$counts"
echo "restore OK"
