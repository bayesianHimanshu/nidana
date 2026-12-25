#!/usr/bin/env bash
# Makes random passwords for the shop's Postgres and stores them in the cluster,
# in a Secret. Use it through "make shop-secret".
#
# Usage: scripts/shop-secret.sh create|check <kubeconfig>
#   create  make the Secret, unless it exists already
#   check   fail if the Secret does not exist; change nothing
set -euo pipefail
cd "$(dirname "$0")/.."

if [ $# -ne 2 ] || { [ "$1" != create ] && [ "$1" != check ]; }; then
	echo "usage: scripts/shop-secret.sh create|check <kubeconfig>" >&2
	exit 1
fi
action=$1 kubeconfig=$2

if [ "$action" = create ]; then
	# The Secret needs its namespace, also before the first "make deploy-shop".
	# Use the manifest, so the namespace always has its Pod Security label.
	kubectl --kubeconfig "$kubeconfig" apply -f shop/deploy/namespace.yaml
fi

# Empty if there is no such Secret. If kubectl fails, the script stops here.
found=$(kubectl --kubeconfig "$kubeconfig" -n shop get secret shop-postgres --ignore-not-found -o name)

if [ "$action" = check ]; then
	if [ -z "$found" ]; then
		echo "The shop has no database passwords yet. Run this first: make shop-secret" >&2
		exit 1
	fi
	exit 0
fi

if [ -n "$found" ]; then
	echo "The Secret shop-postgres exists already, so it was left alone."
	exit 0
fi

# 48 random hex digits.
password() { od -An -N24 -tx1 /dev/urandom | tr -d ' \n'; }

postgres=$(password)
inventory=$(password)
payments=$(password)

# The passwords go to kubectl through its standard input, because everyone on
# this machine can see a command's arguments. "create" and not "apply": apply
# would keep a second copy of them in an annotation.
kubectl --kubeconfig "$kubeconfig" create -f - <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: shop-postgres
  namespace: shop
stringData:
  postgres-password: "$postgres"
  inventory-password: "$inventory"
  payments-password: "$payments"
EOF
