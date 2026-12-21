#!/bin/sh
set -eu
chart=$(dirname "$0")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
helm lint "$chart"
render_mode() {
  mode=$1
  shift
  helm template smoke "$chart" --namespace system --set watch.mode="$mode" "$@" > "$tmp/render.yaml"
  ! grep -q '"secrets"' "$tmp/render.yaml" || exit 1
  grep -q 'automountServiceAccountToken: false' "$tmp/render.yaml"
}
render_mode Single
grep -q 'value: "system"' "$tmp/render.yaml"
if grep -q 'kind: ClusterRole' "$tmp/render.yaml"; then exit 1; fi
render_mode Namespaces --set 'watch.namespaces={red,blue}'
grep -q 'value: "red,blue"' "$tmp/render.yaml"
test "$(grep -c '^kind: Role$' "$tmp/render.yaml")" -eq 3
render_mode Cluster
grep -q '^kind: ClusterRole$' "$tmp/render.yaml"
grep -q 'value: "\*"' "$tmp/render.yaml"
if helm template smoke "$chart" --set watch.mode=Namespaces >/dev/null 2>&1; then exit 1; fi
