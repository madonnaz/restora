#!/usr/bin/env bash
# Verify public chart and image access from a disposable cluster.
set -euo pipefail
version=${1:?pass an exact published chart version}
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-dev\.[0-9]+\.[0-9]+\.g[0-9a-f]{12})?$ ]] || exit 2
work=$(mktemp -d)
name="restora-install-$(openssl rand -hex 6)"
export KUBECONFIG="$work/config"
kindctl() { go run sigs.k8s.io/kind@v0.31.0 "$@"; }
cleanup() {
  kindctl delete cluster --name "$name" --kubeconfig "$KUBECONFIG"
  rm -rf "$work"
}
trap cleanup EXIT
kindctl create cluster --name "$name" --kubeconfig "$KUBECONFIG" --wait 120s
[[ "$(kubectl config current-context)" == "kind-$name" ]]
mkdir "$work/anonymous"
DOCKER_CONFIG="$work/anonymous" HELM_REGISTRY_CONFIG="$work/anonymous/config.json" \
  helm install restora oci://ghcr.io/madonnaz/charts/restora --version "$version" \
    --namespace backups --create-namespace --wait --timeout 4m
kubectl -n backups get deployments
kubectl get crd -o name | grep -c '\.restora\.sh$' | grep -qx 5
kubectl -n backups apply --dry-run=server -f examples/storage-readonly.yaml -f examples/existing-postgres.yaml
kubectl -n backups get deployments -o json | jq -e '
  (.items | length) == 1 and .items[0].status.availableReplicas == 1'
