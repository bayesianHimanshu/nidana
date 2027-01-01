#!/usr/bin/env bash
# Builds and starts fakesnow and the collectors, and stops all of them on
# Ctrl+C. If one of them stops on its own, such as because its port is busy,
# the others are stopped too. Use it through "make dev".
set -euo pipefail
cd "$(dirname "$0")/.."

go build -o bin/dev/ ./cmd/fakesnow ./cmd/collector-changes ./cmd/collector-owners ./cmd/collector-metrics ./cmd/collector-logs

pids=()
stop_all() {
	# A program that has already stopped cannot be stopped again; that is fine.
	kill "${pids[@]}" 2>/dev/null || true
	wait || true
}
trap stop_all EXIT       # runs however this script ends
trap 'exit 0' INT TERM   # Ctrl+C is the normal way to end it

bin/dev/fakesnow -addr 127.0.0.1:8080 & pids+=($!)
bin/dev/collector-changes -addr 127.0.0.1:8081 -snow-url http://127.0.0.1:8080 & pids+=($!)
bin/dev/collector-owners -addr 127.0.0.1:8082 -snow-url http://127.0.0.1:8080 & pids+=($!)
# It asks the Prometheus at port 9090, such as from "make forward-monitoring". If
# there is none, it says so when it is asked, and the others work as usual.
bin/dev/collector-metrics -addr 127.0.0.1:8083 -prometheus-url http://127.0.0.1:9090 & pids+=($!)
# It asks the cluster through "make proxy-logs". Without that, it says so when it is
# asked, and the others work as usual.
bin/dev/collector-logs -addr 127.0.0.1:8084 -kube-url http://127.0.0.1:8001 & pids+=($!)
echo "Starting fakesnow and the collectors. Press Ctrl+C to stop them."

# Wait until any one of them stops. None should, before Ctrl+C.
wait -n || true
echo "One of the programs stopped, so the others are being stopped too." >&2
exit 1
