#!/usr/bin/env bash
# Deploys a folder of manifests to the cluster and waits until every program in
# it is ready. If one is not ready in time, it shows why and fails. Use it
# through "make deploy" or "make deploy-shop".
#
# Usage: scripts/deploy.sh <kubeconfig> <namespace> <folder> <tag> <program>...
set -euo pipefail
cd "$(dirname "$0")/.."

if [ $# -lt 5 ]; then
	echo "usage: scripts/deploy.sh <kubeconfig> <namespace> <folder> <tag> <program>..." >&2
	exit 1
fi
kubeconfig=$1 namespace=$2 folder=$3 tag=$4
shift 4 # what is left in "$@" is the programs

echo "Deploying tag $tag to namespace $namespace"
# The manifests say GIT_COMMIT where the tag goes. No tracked file changes.
kubectl kustomize "$folder" | sed "s/:GIT_COMMIT\$/:$tag/" | kubectl --kubeconfig "$kubeconfig" apply -f -

for program in "$@"; do
	if ! kubectl --kubeconfig "$kubeconfig" -n "$namespace" rollout status "deployment/$program" --timeout=120s; then
		echo
		echo "$program is not ready. Pods in $namespace:"
		kubectl --kubeconfig "$kubeconfig" -n "$namespace" get pods -o wide
		echo
		echo "Recent events in $namespace, newest last:"
		kubectl --kubeconfig "$kubeconfig" -n "$namespace" events | tail -n 20
		exit 1
	fi
done
