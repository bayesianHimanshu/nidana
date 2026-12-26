#!/usr/bin/env bash
# Forwards services in the cluster to the same ports on this machine. Ctrl+C
# stops all of them. If one stops on its own, the others are stopped too. Use
# it through "make forward" or one of the other forward targets.
#
# Usage: scripts/forward.sh <kubeconfig> <namespace> <service>:<port>...
set -euo pipefail

if [ $# -lt 3 ]; then
	echo "usage: scripts/forward.sh <kubeconfig> <namespace> <service>:<port>..." >&2
	exit 1
fi
kubeconfig=$1 namespace=$2
shift 2 # what is left in "$@" is the services

pids=()
stop_all() {
	# One that has already stopped cannot be stopped again; that is fine.
	kill "${pids[@]}" 2>/dev/null || true
	wait || true
}
trap stop_all EXIT       # runs however this script ends
trap 'exit 0' INT TERM   # Ctrl+C is the normal way to end it

for item in "$@"; do
	service=${item%%:*} port=${item##*:}
	kubectl --kubeconfig "$kubeconfig" -n "$namespace" port-forward --address 127.0.0.1 "service/$service" "$port:$port" & pids+=($!)
done
echo "Forwarding from namespace $namespace: $*. Press Ctrl+C to stop."

# Wait until any of them stops. None should, before Ctrl+C.
wait -n || true
echo "A port-forward stopped, so everything is being stopped." >&2
exit 1
