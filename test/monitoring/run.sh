#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
helm template demo charts/restora --namespace system --show-only templates/monitoring.yaml \
  --set monitoring.enabled=true --set monitoring.rules.hold=1m \
  --set monitoring.rules.missingAfter=3m --set monitoring.rules.rpoSeconds=120 \
  --set monitoring.rules.rtoSeconds=90 |
  awk '/^  groups:/{found=1} found{sub(/^  /,"");print} END{if(!found)exit 1}' >"$work/restora.yaml"
cp test/monitoring/rules.yaml "$work/"
docker run --rm --network none --user "$(id -u):$(id -g)" -v "$work:/test:ro" -w /test \
  --entrypoint /bin/promtool prom/prometheus:v3.5.0@sha256:63805ebb8d2b3920190daf1cb14a60871b16fd38bed42b857a3182bc621f4996 \
  test rules rules.yaml
