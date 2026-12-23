#!/usr/bin/env bash
# Called only by the gated GitHub Actions publish job.
set -euo pipefail

[[ "$GITHUB_EVENT_NAME" == push && "$GITHUB_REPOSITORY" == madonnaz/restora ]] || exit 1
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$GITHUB_SHA" == "$(git rev-parse HEAD)" ]] || exit 1
if [[ "$GITHUB_REF" == refs/heads/main ]]; then
  version=main
elif [[ "$GITHUB_REF" =~ ^refs/tags/v([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
  version=$(bash images/version.sh)
  mkdir -p bin/release
  : > bin/release/oci.txt
else
  echo "Unsupported image ref" >&2
  exit 1
fi

publish() {
  local name=$1 repo=$2 prefix=$3 digest
  local image="ghcr.io/$GITHUB_REPOSITORY-$repo"
  local tag="$image:$prefix$version" sha="$image:${prefix}sha-$GITHUB_SHA"
  digest=$(jq -er '."containerimage.digest"' "bin/oci/$name.json")
  # Copy the scanned index and all its children without converting or recompressing.
  jq -e --arg digest "$digest" '[.manifests[].digest] == [$digest]' "bin/oci/$name/index.json" >/dev/null
  # A release binary embeds a different version from a main build of the
  # same commit. Never replace the SHA tag used by an installed dev chart.
  local destination="$tag"
  if [[ "$version" == main ]]; then destination="$sha"; fi
  skopeo copy --all --preserve-digests --retry-times 3 --authfile "$HELM_REGISTRY_CONFIG" \
    "oci:bin/oci/$name" "docker://$destination"
  test "$(oras resolve "$destination")" = "$digest"
  if [[ "$version" == main ]]; then
    oras tag "$image@$digest" "$prefix$version"
    test "$(oras resolve "$tag")" = "$digest"
    echo "Verified $sha at $digest"
  else
    echo "$image@$digest" >> bin/release/oci.txt
  fi
  echo "Verified $tag at $digest"
  oras manifest fetch "$image@$digest" | jq -e '
    [.manifests[].platform | .os + "/" + .architecture] | sort == ["linux/amd64","linux/arm64"]
  ' >/dev/null
  printf '%s\n' "- $tag ($destination, $digest)" >> "$GITHUB_STEP_SUMMARY"
}
bash images/percona-gate.sh
bash images/postgres-gate.sh
bash images/verify-layout.sh
publish percona runner-percona "8.0.36-"
for major in 16 17 18; do
  publish "runner-$major" runner-postgres "$major-"
done
publish operator operator ""
chart=$(cat bin/chart/path)
helm push "$chart" oci://ghcr.io/madonnaz/charts
chart_version=$(basename "$chart" .tgz | cut -d- -f2-)
mkdir -p bin/chart/verified
helm pull oci://ghcr.io/madonnaz/charts/restora --version "$chart_version" --destination bin/chart/verified
cmp "$chart" "bin/chart/verified/$(basename "$chart")"
printf '%s\n' "- \`oci://ghcr.io/madonnaz/charts/restora\` version \`$chart_version\`" >> "$GITHUB_STEP_SUMMARY"

if [[ "$version" != main ]]; then
  test "$chart_version" = "$version"
  repo=ghcr.io/madonnaz/charts/restora
  digest=$(oras resolve "$repo:$version")
  oras manifest fetch "$repo@$digest" | jq -e --arg layer "sha256:$(shasum -a 256 "$chart" | cut -d' ' -f1)" \
    '.layers[0].digest == $layer' >/dev/null
  echo "$repo@$digest" >> bin/release/oci.txt
  cp "$chart" bin/release/
fi
