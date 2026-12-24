#!/usr/bin/env bash
# Forwards both collectors from the cluster to this machine, on the ports
# "nidana investigate" uses by default. Ctrl+C stops both. If one of them stops
# on its own, the other is stopped too. Use it through "make forward".
#
# Usage: scripts/forward.sh <kubeconfig>
set -euo pipefail

kubeconfig=${1:?usage: scripts/forward.sh <kubeconfig>}

pids=()
stop_all() {
	# One that has already stopped cannot be stopped again; that is fine.
	kill "${pids[@]}" 2>/dev/null || true
	wait || true
}
trap stop_all EXIT       # runs however this script ends
trap 'exit 0' INT TERM   # Ctrl+C is the normal way to end it

kubectl --kubeconfig "$kubeconfig" -n nidana port-forward --address 127.0.0.1 service/collector-changes 8081:8081 & pids+=($!)
kubectl --kubeconfig "$kubeconfig" -n nidana port-forward --address 127.0.0.1 service/collector-owners 8082:8082 & pids+=($!)
echo "Forwarding both collectors. Press Ctrl+C to stop."

# Wait until either one stops. Neither should, before Ctrl+C.
wait -n || true
echo "One of the port-forwards stopped, so the other is being stopped too." >&2
exit 1
