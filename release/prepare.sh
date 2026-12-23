#!/usr/bin/env bash
# Assemble only assets from this run. No signing or registry access here.
set -euo pipefail
version=$(bash images/version.sh)
[[ "$GITHUB_REF" == "refs/tags/v$version" ]] || exit 1
cli="bin/dist/$version"
src=bin/release
out=bin/assets
mkdir "$out"
(cd "$cli" && sha256sum --check SHA256SUMS)
for arch in amd64 arm64; do
  for os in linux darwin windows; do
    suffix=tar.gz
    if [[ "$os" == windows ]]; then suffix=zip; fi
    base="$cli/restora_${version}_${os}_$arch"
    cp "$base.$suffix" "$base.cdx.json" "$out/"
  done
  for image in operator runner-16 runner-17 runner-18 percona; do
    cp "$src/$image-$arch.cdx.json" "$out/"
  done
done
for bom in "$out"/*.cdx.json; do
  jq -e '.bomFormat=="CycloneDX" and (.components | type=="array" and length>0)' "$bom" >/dev/null
done
# Expected order is the publication order. Reject missing or foreign digests.
repos=(restora-runner-percona restora-runner-postgres restora-runner-postgres restora-runner-postgres restora-operator charts/restora)
i=0
while IFS= read -r ref || [[ -n "$ref" ]]; do
  [[ "$ref" == "ghcr.io/madonnaz/${repos[$i]}@"* && "${ref#*@}" =~ ^sha256:[0-9a-f]{64}$ ]] || exit 1
  i=$((i+1))
done < "$src/oci.txt"
test "$i" = 6
test "$(sort -u "$src/oci.txt" | wc -l)" -eq 6
cp "$src/oci.txt" "$src/restora-$version.tgz" "$out/"
printf '%s\n' "$GITHUB_SHA" > "$out/COMMIT"
(cd "$out" && sha256sum * > SHA256SUMS && sha256sum --check SHA256SUMS)
