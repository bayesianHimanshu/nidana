#!/usr/bin/env bash
# Copies images from this machine to the cluster's nodes, which are Multipass
# VMs. Use it through "make load".
#
# It copies a file and compares checksums. Piping the images straight into
# "multipass exec" is shorter, but the stream can be cut off on the way.
#
# Usage: scripts/load.sh "<node> <node>..." <image>...
set -euo pipefail
cd "$(dirname "$0")/.."

nodes=${1:?usage: scripts/load.sh \"<nodes>\" <image>...}
shift # what is left in "$@" is the images

local_tar=dist/nidana-images.tar
node_tar=/home/ubuntu/nidana-images.tar

node="" # the node we are working on, or empty between nodes
clean_up() {
	rm -f "$local_tar"
	if [ -n "$node" ]; then
		echo "Loading the images on $node failed. Stopping here." >&2
		multipass exec "$node" -- rm -f "$node_tar" ||
			echo "Could not delete $node_tar on $node. Please delete it yourself." >&2
	fi
}
trap clean_up EXIT         # runs however this script ends
trap 'exit 130' INT TERM   # so that Ctrl+C cleans up too

echo "Saving $*"
mkdir -p dist
nerdctl save -o "$local_tar" "$@"
want=$(sha256sum "$local_tar")
want=${want%% *} # sha256sum prints "<checksum>  <file>"; keep the checksum

for node in $nodes; do
	echo "Copying the images to $node"
	multipass transfer "$local_tar" "$node:$node_tar"

	got=$(multipass exec "$node" -- sha256sum "$node_tar")
	got=${got%% *}
	if [ "$got" != "$want" ]; then
		echo "The copy on $node is damaged: its sha256 is $got, not $want." >&2
		exit 1
	fi

	# k8s.io is the containerd namespace where Kubernetes looks for images.
	echo "Importing the images on $node"
	multipass exec "$node" -- sudo ctr -n k8s.io images import "$node_tar"
	multipass exec "$node" -- rm -f "$node_tar"
	node=""
done
echo "Loaded the images on: $nodes"
