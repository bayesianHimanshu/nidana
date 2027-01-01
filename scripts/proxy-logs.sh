#!/usr/bin/env bash
# Lets collector-logs on this machine read the shop's logs, through "kubectl proxy"
# at 127.0.0.1:8001. The proxy has all your own rights, so it only lets through what
# the collector asks for: the list of the shop's pods, and their logs. Ctrl+C stops
# it. Use it through "make proxy-logs".
#
# Usage: scripts/proxy-logs.sh <kubeconfig>
set -euo pipefail

if [ $# -ne 1 ]; then
	echo "usage: scripts/proxy-logs.sh <kubeconfig>" >&2
	exit 1
fi

exec kubectl --kubeconfig "$1" proxy --address=127.0.0.1 --port=8001 \
	--accept-paths='^/api/v1/namespaces/shop/pods(/[a-z0-9.-]+/log)?$' \
	--reject-methods='^(POST|PUT|PATCH|DELETE|OPTIONS|CONNECT|TRACE)$'
