#!/usr/bin/env bash
# Sends traffic to the shop that "make dev-shop" started, until Ctrl+C. Use it
# through "make dev-traffic".
#
# "make forward-shop" uses the same port, but leads to the cluster. So this
# first checks that the program on that port is the storefront on this machine.
set -euo pipefail
cd "$(dirname "$0")/.."

port=8090
listener=$(ss -Hltnp "sport = :$port")
if [ -z "$listener" ]; then
	echo "Nothing listens on port $port. Start \"make dev-shop\" first, in another terminal." >&2
	exit 1
fi
if [[ $listener != *'"storefront"'* ]]; then
	echo "Port $port does not belong to \"make dev-shop\". It may be \"make forward-shop\", which" >&2
	echo "leads to the cluster, so no traffic is sent. This is what listens there:" >&2
	echo "$listener" >&2
	exit 1
fi

go build -o bin/dev-traffic/ ./shop/traffic
exec bin/dev-traffic/traffic -storefront-url "http://127.0.0.1:$port"
