#!/usr/bin/env bash
# Builds and starts the shop's five services, and stops all of them on Ctrl+C.
# If one of them stops on its own, such as because its port is busy, the others
# are stopped too. Use it through "make dev-shop". It can run beside "make dev".
set -euo pipefail
cd "$(dirname "$0")/.."

go build -o bin/dev-shop/ ./shop/storefront ./shop/catalog ./shop/checkout ./shop/payments ./shop/inventory

pids=()
stop_all() {
	# A program that has already stopped cannot be stopped again; that is fine.
	kill "${pids[@]}" 2>/dev/null || true
	wait || true
}
trap stop_all EXIT       # runs however this script ends
trap 'exit 0' INT TERM   # Ctrl+C is the normal way to end it

catalog=127.0.0.1:8091 checkout=127.0.0.1:8092 payments=127.0.0.1:8093 inventory=127.0.0.1:8094
bin/dev-shop/catalog -addr $catalog & pids+=($!)
bin/dev-shop/payments -addr $payments & pids+=($!)
bin/dev-shop/inventory -addr $inventory & pids+=($!)
bin/dev-shop/checkout -addr $checkout -inventory-url http://$inventory -payments-url http://$payments & pids+=($!)
bin/dev-shop/storefront -addr 127.0.0.1:8090 -catalog-url http://$catalog -checkout-url http://$checkout & pids+=($!)
echo "Starting the shop on http://127.0.0.1:8090. Press Ctrl+C to stop it."

# Wait until any one of them stops. None should, before Ctrl+C.
wait -n || true
echo "One of the services stopped, so the others are being stopped too." >&2
exit 1
