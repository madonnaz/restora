#!/usr/bin/env bash
# Check every local OCI index before the first registry write. Trivy uses the
# platform-specific config digest as ImageID when scanning an OCI layout.
set -euo pipefail

verify_layout() {
  local name=$1 dir="bin/oci/$1" index child arch config report
  index=$(jq -er '."containerimage.digest"' "$dir.json")
  jq -e --arg digest "$index" '[.manifests[].digest] == [$digest]' "$dir/index.json" >/dev/null
  index="$dir/blobs/sha256/${index#sha256:}"
  jq -e '[.manifests[].platform | .os + "/" + .architecture] | sort == ["linux/amd64","linux/arm64"]' "$index" >/dev/null
  for arch in amd64 arm64; do
    child=$(jq -er --arg arch "$arch" '.manifests[] | select(.platform.architecture == $arch) | .digest' "$index")
    config=$(jq -er '.config.digest' "$dir/blobs/sha256/${child#sha256:}")
    report="bin/reports/$name-$arch.json"
    if ! jq -se --arg arch "$arch" --arg config "$config" --arg name "$name" '
      length == 1 and (.[0] |
        .Metadata.ImageID == $config and .Metadata.ImageConfig.os == "linux" and
        .Metadata.ImageConfig.architecture == $arch and
        any(.Results[]; .Type == "gobinary" and .Target ==
          (if $name == "operator" then "operator" else "usr/local/bin/restora-runner" end)) and
        all(.Results[].Vulnerabilities[]?; .Severity != "CRITICAL" or (.FixedVersion // "") == ""))
    ' "$report" >/dev/null; then
      echo "Missing, mismatched or failed Trivy report: $report" >&2
      exit 1
    fi
  done
}

for image in operator percona runner-16 runner-17 runner-18; do
  verify_layout "$image"
done
