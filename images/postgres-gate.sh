#!/usr/bin/env bash
# Reject incomplete reports as well as vulnerabilities without a known fix.
set -euo pipefail
for major in 16 17 18; do
  for arch in amd64 arm64; do
    report="bin/reports/runner-$major-$arch.json"
    if ! jq -se --arg arch "$arch" --arg pg "postgresql$major" '
      length == 1 and (.[0] |
        .Metadata.ImageConfig.architecture == $arch and
        any(.Results[]; .Class == "os-pkgs" and .Type == "alpine" and
          (any(.Packages[]; .Name == $pg) and any(.Packages[]; .Name == ($pg + "-client")))) and
        any(.Results[]; .Type == "gobinary" and .Target == "usr/local/bin/restora-runner") and
        all(.Results[].Vulnerabilities[]?; .Severity != "HIGH" and .Severity != "CRITICAL"))
    ' "$report" >/dev/null; then
      echo "PostgreSQL $major requires a complete scan with no HIGH or CRITICAL findings ($arch). See $report" >&2
      exit 1
    fi
  done
done
