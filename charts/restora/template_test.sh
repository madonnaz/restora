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
  grep -A1 -F 'resources: ["pods"]' "$tmp/render.yaml" | grep -Fxq '    verbs: ["list"]'
  grep -A1 -F 'resources: ["configmaps"]' "$tmp/render.yaml" | grep -Fxq '    verbs: ["get", "create"]'
  grep -q 'automountServiceAccountToken: false'  "$tmp/render.yaml"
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

# Default installations must not depend on monitoring CRDs or external receivers.
if grep -Eq '^kind: (ServiceMonitor|PrometheusRule|AlertmanagerConfig|ConfigMap)$' "$tmp/render.yaml"; then exit 1; fi
helm template smoke "$chart" --namespace system --set monitoring.enabled=true > "$tmp/basic"
grep -q '^kind: ServiceMonitor$' "$tmp/basic"
grep -q '^kind: PrometheusRule$' "$tmp/basic"
if grep -Eq 'kind: AlertmanagerConfig|RestoraR[PT]OExceeded' "$tmp/basic"; then exit 1; fi
helm template smoke "$chart" --namespace system -f "$chart/monitoring-values.yaml" > "$tmp/all"
grep -q '^kind: AlertmanagerConfig$' "$tmp/all"
grep -q 'chatID: -1001234567890' "$tmp/all"
grep -q 'slackConfigs:' "$tmp/all"
grep -q 'urlSecret:' "$tmp/all"
test "$(grep -c 'sendResolved: true' "$tmp/all")" = 3
test "$(grep -c 'alert: Restora' "$tmp/all")" = 10
grep -q 'restora.json: |' "$tmp/all"
grep -q '"uid": "restora-recovery"' "$tmp/all"
if helm template smoke "$chart" --set monitoring.notifications.enabled=true >/dev/null 2>&1; then exit 1; fi
if helm template smoke "$chart" --set monitoring.enabled=true --set monitoring.notifications.enabled=true >/dev/null 2>&1; then exit 1; fi
if helm template smoke "$chart" --set monitoring.enabled=true --set monitoring.rules.rtoSeconds=-1 >/dev/null 2>&1; then exit 1; fi
