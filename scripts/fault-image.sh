#!/usr/bin/env bash
# Builds the image of a fault and loads it on the nodes: the commit that its
# service runs in the cluster now, plus one patch from internal/inject. It changes
# nothing in the cluster. Use it through "make fault-image".
#
# It works in a temporary copy of that commit, never in this folder, so what you
# are working on is neither used nor touched.
#
# Usage: scripts/fault-image.sh <kubeconfig> "<node> <node>..." <registry> <folder of the injector> <fault>
set -euo pipefail
cd "$(dirname "$0")/.."

if [ $# -ne 5 ]; then
	echo "usage: scripts/fault-image.sh <kubeconfig> \"<nodes>\" <registry> <folder of the injector> <fault>" >&2
	exit 1
fi
kubeconfig=$1 nodes=$2 registry=$3 injector_dir=$4 fault=$5

patch=$PWD/internal/inject/$fault.patch
if [ ! -f "$patch" ]; then
	echo "There is no patch for a fault called \"$fault\"." >&2
	exit 1
fi

# The fault belongs to the service whose folder the patch changes. A path that is not
# in shop/<service>/ stays as it is, and is no service then.
service=$({ git apply --numstat "$patch" || true; } | cut -f3 | sed -E 's|^shop/([^/]+)/.*|\1|' | sort -u)
if [[ ! $service =~ ^[a-z]+$ ]] || [ ! -f "shop/$service/main.go" ]; then
	echo "Cannot tell which service $patch belongs to. It must change files of exactly one, but it changes:" >&2
	echo "$service" >&2
	exit 1
fi

# A planted fault is not a commit, so nothing can be built on top of it.
if [ -e "$injector_dir/active.json" ]; then
	echo "A fault is planted, or was not cleaned up. Run this first: go run ./cmd/injector revert" >&2
	exit 1
fi

image=$(kubectl --kubeconfig "$kubeconfig" --request-timeout=20s -n shop get deployment "$service" \
	-o "jsonpath={.spec.template.spec.containers[?(@.name==\"$service\")].image}")
current=${image##*:}
if [[ ! $current =~ ^[0-9a-f]{7,40}$ ]] || ! git rev-parse --verify --quiet "$current^{commit}" >/dev/null; then
	echo "$service runs $image, and \"$current\" is not a commit in this repository." >&2
	echo "Either a fault is planted, so revert it first, or that commit is not on this machine, so fetch it." >&2
	exit 1
fi

# The injector works out the commit in the same way; see commitAndTag in
# internal/inject/release.go. The new tag is as long as the current one.
commit=$({ printf '%s\n' "$current"; cat "$patch"; } | sha1sum)
tag=${commit:0:${#current}}

copy=$(mktemp -d)
trap 'rm -rf "$copy"' EXIT
trap 'exit 130' INT TERM

git archive "$current" | tar -x -C "$copy"
# If the copy were inside a Git repository, "git apply" could skip files without
# a word. The ceiling stops it from looking for one in the folders above.
if ! (cd "$copy" && GIT_CEILING_DIRECTORIES=$(dirname "$copy") git apply "$patch"); then
	echo "The patch does not fit commit $current. Deploy a newer shop first, or update the patch." >&2
	exit 1
fi

new=$registry/$service:$tag
echo "Building $new"
nerdctl build -f "$copy/Containerfile" --build-arg "PACKAGE=shop/$service" -t "$new" "$copy"
scripts/load.sh "$nodes" "$new"
echo "Ready. To plant it: go run ./cmd/injector plant $fault"
