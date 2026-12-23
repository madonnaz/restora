#!/usr/bin/env bash
# Keep the exact multi-platform indexes for publication after all scans pass.
set -euo pipefail
version=$(bash images/version.sh)
mkdir -p bin/oci bin/reports
failed=0
scan() {
  local name=$1 file=$2 arch digest layout report single
  shift 2
  layout="bin/oci/$name"
  docker buildx build --no-cache --platform linux/amd64,linux/arm64 --provenance=false \
    --label "org.opencontainers.image.source=https://github.com/$GITHUB_REPOSITORY" \
    --label "org.opencontainers.image.revision=$GITHUB_SHA" \
    --label "org.opencontainers.image.version=$version" \
    --file "images/$file.Dockerfile" --output "type=oci,tar=false,dest=$layout" \
    --metadata-file "$layout.json" "$@" bin/linux
  digest=$(jq -er '."containerimage.digest"' "$layout.json")
  for arch in amd64 arm64; do
    single=$(mktemp -d)
    oras cp --platform "linux/$arch" --from-oci-layout --to-oci-layout \
      "$layout@$digest" "$single:scan"
    report="bin/reports/$name-$arch.json"
    trivy image --scanners vuln --no-progress --severity HIGH,CRITICAL \
      --format json --output "$report" --input "$single"
    if [[ "$version" != sha-* ]]; then
      mkdir -p bin/release
      trivy image --format cyclonedx --input "$single" --output "bin/release/$name-$arch.cdx.json"
    fi
    rm -rf "$single"
    jq -e --arg arch "$arch" '.Metadata.ImageConfig.architecture == $arch and (.Results | length > 0)' "$report" >/dev/null
    if ! jq -e '[.Results[]?.Vulnerabilities[]? | select(.Severity=="CRITICAL" and (.FixedVersion // "")!="")] | length == 0' "$report" >/dev/null; then
      echo "Fixable critical vulnerabilities in $name ($arch), see $report" >&2
      failed=1
    fi
  done
}
scan operator operator
for major in 16 17 18; do
  scan "runner-$major" runner --build-arg "PG=$major"
done
scan percona percona
bash images/percona-gate.sh
bash images/postgres-gate.sh
exit "$failed"
