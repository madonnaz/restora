#!/usr/bin/env bash
# Verify tag selection and rejection paths without contacting a registry.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GITHUB_EVENT_NAME=push GITHUB_REPOSITORY=madonnaz/restora
export GITHUB_SHA GITHUB_STEP_SUMMARY="$work/summary" GITHUB_REF=refs/heads/main
GITHUB_SHA=$(git rev-parse HEAD)
export LOG="$work/oras.log"
cat > "$work/oras" <<'STUB'
#!/usr/bin/env bash
echo "$*" >> "$LOG"
case "$1" in
  resolve) echo "sha256:example" ;;
  manifest) echo '{"manifests":[{"platform":{"os":"linux","architecture":"amd64"}},{"platform":{"os":"linux","architecture":"arm64"}}]}' ;;
  pull) cp bin/chart/restora-test.tgz "$6/" ;;
esac
STUB
chmod +x "$work/oras"
cp "$work/oras" "$work/helm"
cp "$work/oras" "$work/skopeo"
export HELM_REGISTRY_CONFIG="$work/auth.json"
mkdir -p "$work/bin/oci" "$work/bin/chart" "$work/images"
cp images/publish.sh images/percona-gate.sh "$work/images/"
touch "$work/bin/chart/restora-test.tgz"
echo bin/chart/restora-test.tgz > "$work/bin/chart/path"
for name in operator percona runner-16 runner-17 runner-18; do
  mkdir -p "$work/bin/oci/$name"
  echo '{"manifests":[{"digest":"sha256:example"}]}' > "$work/bin/oci/$name/index.json"
  echo '{"containerimage.digest":"sha256:example"}' > "$work/bin/oci/$name.json"
done
export GIT_DIR="$(git rev-parse --absolute-git-dir)"
cd "$work"
export PATH="$work:$PATH"

reject() {
  if env "$@" bash images/publish.sh 2>/dev/null; then
    echo "Unexpected publish for $*" >&2
    exit 1
  fi
  test ! -s "$LOG"
}
reject GITHUB_EVENT_NAME=pull_request
reject GITHUB_EVENT_NAME=workflow_dispatch
reject GITHUB_REPOSITORY=another/restora
reject GITHUB_REF=refs/heads/feature
reject GITHUB_REF=refs/tags/v1.0.0-rc1
reject GITHUB_SHA=0000000000000000000000000000000000000000

mkdir -p bin/reports
report() {
  jq -n --arg arch "$1" --arg severity "$2" '{
    Metadata:{ImageConfig:{architecture:$arch}},
    Results:[{Class:"os-pkgs",Type:"oracle"},
             {Type:"gobinary",Target:"usr/local/bin/restora-runner",
              Vulnerabilities:(if $severity=="" then [] else [{Severity:$severity}] end)}]
  }' > "bin/reports/percona-$1.json"
}
report amd64 ""
reject
: > bin/reports/percona-arm64.json
reject
cp bin/reports/percona-amd64.json bin/reports/percona-arm64.json
reject
jq 'del(.Results[0]) | .Metadata.ImageConfig.architecture="arm64"' bin/reports/percona-amd64.json > bin/reports/percona-arm64.json
reject
report arm64 HIGH
reject
report arm64 ""
report amd64 CRITICAL
reject
report amd64 ""
for version in main 1.2.3; do
  if [[ "$version" != main ]]; then GITHUB_REF=refs/tags/v$version; fi
  : > "$LOG"
  bash images/publish.sh
  test "$(grep -c '^copy --all --preserve-digests ' "$LOG")" = 5
  grep -Fxq "push bin/chart/restora-test.tgz oci://ghcr.io/madonnaz/charts" "$LOG"
  for image in operator: runner-percona:8.0.36- runner-postgres:16- runner-postgres:17- runner-postgres:18-; do
    imagePrefix=${image#*:}
    base="ghcr.io/madonnaz/restora-$image"
    grep -Fq -- "docker://${base}sha-$GITHUB_SHA" "$LOG"
    grep -Fxq "tag ${base%:*}@sha256:example $imagePrefix$version" "$LOG"
  done
done
