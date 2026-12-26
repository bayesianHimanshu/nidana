#!/usr/bin/env bash
# Builds and starts the shop's five services and a Postgres for them, and stops
# them all on Ctrl+C. Use it through "make dev-shop". It can run beside
# "make dev" and "make check".
#
# If a service stops, it is started again, as Kubernetes would do. If it stops
# within 5 seconds, something is wrong, such as a busy port, and everything is
# stopped.
#
# The data is kept while this runs, also if you stop and start Postgres or a
# service. It is deleted at the end.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/postgres.sh

go build -o bin/dev-shop/ ./shop/storefront ./shop/catalog ./shop/checkout ./shop/payments ./shop/inventory

postgres=nidana-dev-shop-postgres-$$
declare -A pids started # by service

stop_all() {
	trap '' INT TERM # finish this, also if Ctrl+C is pressed again
	# A program that has already stopped cannot be stopped again; that is fine.
	kill "${pids[@]}" 2>/dev/null || true
	wait || true
	# -v also deletes the volume with the data.
	nerdctl rm -f -v "$postgres" >/dev/null 2>&1 || true
}
trap stop_all EXIT       # runs however this script ends
trap 'exit 0' INT TERM   # Ctrl+C is the normal way to end it

catalog=127.0.0.1:8091 checkout=127.0.0.1:8092 payments=127.0.0.1:8093 inventory=127.0.0.1:8094
postgres_port=8095

start() {
	local service=$1
	case $service in
	catalog) bin/dev-shop/catalog -addr $catalog & ;;
	# Each service gets only its own password.
	payments)
		PGHOST=127.0.0.1 PGPORT=$postgres_port PGUSER=payments PGDATABASE=payments PGPASSWORD=$PAYMENTS_DB_PASSWORD \
			bin/dev-shop/payments -addr $payments & ;;
	inventory)
		PGHOST=127.0.0.1 PGPORT=$postgres_port PGUSER=inventory PGDATABASE=inventory PGPASSWORD=$INVENTORY_DB_PASSWORD \
			bin/dev-shop/inventory -addr $inventory -restock-every 60s & ;;
	checkout) bin/dev-shop/checkout -addr $checkout -inventory-url http://$inventory -payments-url http://$payments & ;;
	storefront) bin/dev-shop/storefront -addr 127.0.0.1:8090 -catalog-url http://$catalog -checkout-url http://$checkout & ;;
	esac
	pids[$service]=$!
	started[$service]=$SECONDS
}

echo "Starting Postgres"
start_postgres "$postgres" $postgres_port
for service in catalog payments inventory checkout storefront; do
	start $service
done
cat <<EOF
Starting the shop on http://127.0.0.1:8090. Press Ctrl+C to stop it.
In another terminal you can break it:
  pkill -f bin/dev-shop/inventory    stop a service; it is started again
  nerdctl stop $postgres
  nerdctl start $postgres
EOF

while true; do
	# Wait until any one of them stops, and find out which.
	stopped=
	wait -n -p stopped || true
	for service in "${!pids[@]}"; do
		if [ "${pids[$service]}" = "$stopped" ]; then
			break
		fi
	done
	if [ $((SECONDS - started[$service])) -lt 5 ]; then
		echo "$service stopped soon after it started, so everything is being stopped." >&2
		exit 1
	fi
	echo "$service stopped. Starting it again." >&2
	start "$service"
done
