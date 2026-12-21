#!/usr/bin/env bash
# Require coverage of both the OS and the Go runner on each platform.
set -euo pipefail
for arch in amd64 arm64; do
  report="bin/reports/percona-$arch.json"
  if ! jq -se --arg arch "$arch" '
    length == 1 and (.[0] |
    .Metadata.ImageConfig.architecture == $arch and
    any(.Results[]; .Class == "os-pkgs" and .Type == "oracle") and
    any(.Results[]; .Type == "gobinary" and .Target == "usr/local/bin/restora-runner") and
    all(.Results[].Vulnerabilities[]?; .Severity != "HIGH" and .Severity != "CRITICAL"))
  ' "$report" >/dev/null; then
    echo "Percona requires complete scans with no HIGH or CRITICAL findings ($arch). See $report" >&2
    exit 1
  fi
done
