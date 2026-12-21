#!/usr/bin/env bash
set -euo pipefail
app=$(bash images/version.sh)
version=$app
if [[ "$app" == sha-* ]]; then
  base=$(awk '/^version:/ {print $2}' charts/restora/Chart.yaml)
  version="$base-dev.$GITHUB_RUN_NUMBER.$GITHUB_RUN_ATTEMPT.g${GITHUB_SHA:0:12}"
fi
mkdir -p bin/chart
helm package charts/restora --version "$version" --app-version "$app" -d bin/chart
chart="bin/chart/restora-$version.tgz"
test "$(helm show crds "$chart" | grep -c '^kind: CustomResourceDefinition$')" = 5
manifest=$(helm template restora "$chart")
grep -Fq "ghcr.io/madonnaz/restora-operator:$app\"" <<< "$manifest"
grep -Fq "ghcr.io/madonnaz/restora-runner-postgres:%s-$app\"" <<< "$manifest"
echo "$chart" > bin/chart/path
