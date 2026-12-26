#!/usr/bin/env bash
# Deploys a folder of manifests to the cluster and waits until everything named
# is ready. If something is not ready in time, it shows why and fails. Use it
# through "make deploy" or one of the other deploy targets.
#
# Usage: scripts/deploy.sh <kubeconfig> <namespace> <folder> <tag> <workload>...
# A workload is a kind and a name, such as deployment/checkout. The tag is that of
# our own images. If a folder has none of those, use "none".
set -euo pipefail
cd "$(dirname "$0")/.."

if [ $# -lt 5 ]; then
	echo "usage: scripts/deploy.sh <kubeconfig> <namespace> <folder> <tag> <workload>..." >&2
	exit 1
fi
kubeconfig=$1 namespace=$2 folder=$3 tag=$4
shift 4 # what is left in "$@" is the workloads

if [ "$tag" = none ]; then
	echo "Deploying to namespace $namespace"
else
	echo "Deploying tag $tag to namespace $namespace"
fi
# The manifests say GIT_COMMIT where the tag goes. No tracked file changes.
kubectl kustomize "$folder" | sed "s/:GIT_COMMIT\$/:$tag/" | kubectl --kubeconfig "$kubeconfig" apply -f -

for workload in "$@"; do
	timeout=120s
	case $workload in
	statefulset/* | deployment/prometheus) timeout=300s ;; # the node may have to download the image first
	esac
	if ! kubectl --kubeconfig "$kubeconfig" -n "$namespace" rollout status "$workload" --timeout="$timeout"; then
		echo
		echo "$workload is not ready. Pods in $namespace:"
		kubectl --kubeconfig "$kubeconfig" -n "$namespace" get pods -o wide
		echo
		echo "Recent events in $namespace, newest last:"
		kubectl --kubeconfig "$kubeconfig" -n "$namespace" events | tail -n 20
		echo
		echo "Last log lines of $workload:"
		# There are none if its container never started.
		kubectl --kubeconfig "$kubeconfig" -n "$namespace" logs "$workload" --tail=20 || true
		exit 1
	fi
done
