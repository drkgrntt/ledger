#!/usr/bin/env bash
# Compares two databases in one local Postgres container: a source and a
# restore of its backup. Prints a fingerprint of each and fails on any
# difference. Fingerprint: per table, the row count and a hash of every row;
# per org, invoice, payment, expense, time and mileage totals and the highest
# invoice number. Usage: scripts/restore-compare.sh CONTAINER USER SOURCE_DB RESTORED_DB
# The container must be a throwaway holding test data, never production.
set -euo pipefail

if [[ $# -ne 4 ]]; then
	echo "usage: $0 CONTAINER USER SOURCE_DB RESTORED_DB" >&2
	exit 2
fi
container=$1 user=$2 src=$3 restored=$4

fingerprint() {
	docker exec -i "$container" psql -U "$user" -d "$1" -XAt -F ' ' -v ON_ERROR_STOP=1 <<'SQL'
SELECT format('SELECT %L, count(*), md5(coalesce(string_agg(t::text, %L ORDER BY t::text), %L)) FROM %I.%I t',
	'table ' || tablename, '|', '', schemaname, tablename)
FROM pg_tables
WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
ORDER BY schemaname, tablename
\gexec
SELECT 'org ' || o.name,
	'invoices=' || (SELECT count(*) FROM invoices WHERE org_id = o.id),
	'invoiced=' || (SELECT coalesce(sum(total_cents), 0) FROM invoices WHERE org_id = o.id AND status <> 'void'),
	'paid=' || (SELECT coalesce(sum(amount_cents), 0) FROM payments WHERE org_id = o.id),
	'expenses=' || (SELECT coalesce(sum(amount_cents), 0) FROM expenses WHERE org_id = o.id),
	'seconds=' || (SELECT coalesce(sum(duration_seconds), 0) FROM time_entries WHERE org_id = o.id),
	'miles=' || (SELECT coalesce(sum(miles), 0) FROM trips WHERE org_id = o.id),
	'max_invoice=' || (SELECT coalesce(max(number), '-') FROM invoices WHERE org_id = o.id),
	'next_number=' || (SELECT next_invoice_number FROM business_settings WHERE org_id = o.id)
FROM orgs o ORDER BY o.name;
SQL
}

a=$(fingerprint "$src")
b=$(fingerprint "$restored")
if [[ -z $a ]]; then
	echo "source has no tables" >&2
	exit 1
fi
echo "$a"
if [[ $a == "$b" ]]; then
	echo "MATCH: $(wc -l <<<"$a") lines identical"
else
	echo "MISMATCH (< source, > restored):" >&2
	diff <(echo "$a") <(echo "$b") >&2 || true
	exit 1
fi
