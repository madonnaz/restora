#!/usr/bin/env bash
# Called only by the gated GitHub Actions publish job.
set -euo pipefail

[[ "$GITHUB_EVENT_NAME" == push && "$GITHUB_REPOSITORY" == madonnaz/restora ]] || exit 1
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$GITHUB_SHA" == "$(git rev-parse HEAD)" ]] || exit 1
if [[ "$GITHUB_REF" == refs/heads/main ]]; then
  version=main
elif [[ "$GITHUB_REF" =~ ^refs/tags/v([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
  version=${BASH_REMATCH[1]}
else
  echo "Unsupported image ref" >&2
  exit 1
fi

publish() {
  local name=$1 repo=$2 prefix=$3 digest
  local image="ghcr.io/$GITHUB_REPOSITORY-$repo"
  local tag="$image:$prefix$version" sha="$image:${prefix}sha-$GITHUB_SHA"
  digest=$(jq -er '."containerimage.digest"' "bin/oci/$name.json")
  oras cp --from-oci-layout "bin/oci/$name@$digest" "$sha,$prefix$version"
  printf '%s\n' "- \`$tag\` (\`$sha\`)" >> "$GITHUB_STEP_SUMMARY"
}
bash images/percona-gate.sh
publish percona runner-percona "8.0.36-"
for major in 16 17 18; do
  publish "runner-$major" runner-postgres "$major-"
done
publish operator operator ""
chart=$(cat bin/chart/path)
helm push "$chart" oci://ghcr.io/madonnaz/charts
printf '%s\n' "- \`oci://ghcr.io/madonnaz/charts/restora\` version \`$(basename "$chart" .tgz | cut -d- -f2-)\`" >> "$GITHUB_STEP_SUMMARY"
