#!/usr/bin/env bash
# Runs a command that needs a Postgres to test with. Starts a throwaway one and
# removes it afterwards, also if the command fails or on Ctrl+C. Use it through
# "make test" or "make check".
#
# To use a Postgres of your own, set SHOP_TEST_DATABASE_URL to the URL of its
# superuser. It must have run shop/deploy/postgres-init.sql, with the same
# INVENTORY_DB_PASSWORD and PAYMENTS_DB_PASSWORD as now.
#
# Usage: scripts/with-postgres.sh <command> [<argument>...]
set -euo pipefail
cd "$(dirname "$0")/.."

if [ -n "${SHOP_TEST_DATABASE_URL:-}" ]; then
	exec "$@"
fi

source scripts/postgres.sh

# A name of our own, so that this can run twice at the same time.
container=nidana-test-postgres-$$
remove_postgres() {
	trap '' INT TERM # finish this, also if Ctrl+C is pressed again
	nerdctl rm -f -v "$container" >/dev/null 2>&1 || true
}
trap remove_postgres EXIT
trap 'exit 130' INT TERM

# Rootless nerdctl cannot pick a free port, so find one where nobody answers.
while
	port=$((20000 + RANDOM % 10000))
	(exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null
do :; done

# Keep the data in memory: it is faster, and nothing is left behind.
start_postgres "$container" "$port" --tmpfs /var/lib/postgresql

export INVENTORY_DB_PASSWORD PAYMENTS_DB_PASSWORD
export SHOP_TEST_DATABASE_URL="postgres://postgres:$POSTGRES_PASSWORD@127.0.0.1:$port/postgres?sslmode=disable"
"$@"
