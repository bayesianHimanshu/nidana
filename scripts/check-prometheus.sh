#!/usr/bin/env bash
# Checks monitoring/prometheus.yml with promtool, from the same image as the
# cluster uses. Use it through "make check-prometheus".
set -euo pipefail
cd "$(dirname "$0")/.."

image=$(sed -n 's/^ *image: *//p' monitoring/prometheus.yaml)
nerdctl run --rm --network none --entrypoint /bin/promtool \
	-v "$PWD/monitoring/prometheus.yml:/prometheus.yml:ro" \
	"$image" check config /prometheus.yml
