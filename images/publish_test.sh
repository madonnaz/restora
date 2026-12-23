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
  manifest) if [[ "$3" == ghcr.io/madonnaz/charts/restora@* ]]; then
              echo '{"layers":[{"digest":"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}]}'
              exit
            fi
            echo '{"manifests":[{"platform":{"os":"linux","architecture":"amd64"}},{"platform":{"os":"linux","architecture":"arm64"}}]}' ;;
  pull) cp "bin/chart/restora-$4.tgz" "$6/" ;;
esac
STUB
chmod +x "$work/oras"
cp "$work/oras" "$work/helm"
cp "$work/oras" "$work/skopeo"
export HELM_REGISTRY_CONFIG="$work/auth.json"
mkdir -p "$work/bin/oci" "$work/bin/chart" "$work/images"
cp images/version.sh images/publish.sh images/percona-gate.sh images/postgres-gate.sh images/verify-layout.sh "$work/images/"
touch "$work/bin/chart/restora-test.tgz"
echo bin/chart/restora-test.tgz > "$work/bin/chart/path"
for name in operator percona runner-16 runner-17 runner-18; do
  blobs="$work/bin/oci/$name/blobs/sha256"
  mkdir -p "$blobs"
  echo '{"manifests":[{"platform":{"os":"linux","architecture":"amd64"},"digest":"sha256:amd64"},{"platform":{"os":"linux","architecture":"arm64"},"digest":"sha256:arm64"}]}' > "$blobs/example"
  for arch in amd64 arm64; do
    jq -n --arg id "sha256:$name-$arch" '{config:{digest:$id}}' > "$blobs/$arch"
  done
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
mkdir -p bin/reports
report() {
  jq -n --arg arch "$1" --arg severity "$2" '{
    Metadata:{ImageID:("sha256:percona-"+$arch),ImageConfig:{architecture:$arch,os:"linux"}},
    Results:[{Class:"os-pkgs",Type:"oracle"},
             {Type:"gobinary",Target:"usr/local/bin/restora-runner",
              Vulnerabilities:(if $severity=="" then [] else [{Severity:$severity}] end)}]
  }' > "bin/reports/percona-$1.json"
}
pg_report() {
  jq -n --arg arch "$2" --arg pg "postgresql$1" --arg severity "$3" '{
    Metadata:{ImageID:("sha256:runner-"+($pg|ltrimstr("postgresql"))+"-"+$arch),ImageConfig:{architecture:$arch,os:"linux"}},
    Results:[{Class:"os-pkgs",Type:"alpine",Packages:[{Name:$pg},{Name:($pg+"-client")}],
              Vulnerabilities:(if $severity=="" then [] else [{Severity:$severity}] end)},
             {Type:"gobinary",Target:"usr/local/bin/restora-runner"}]
  }' > "bin/reports/runner-$1-$2.json"
}
operator_report() {
  jq -n --arg arch "$1" --arg id "$2" '{
    Metadata:{ImageID:$id,ImageConfig:{architecture:$arch,os:"linux"}},
    Results:[{Type:"gobinary",Target:"operator"}]
  }' > "bin/reports/operator-$1.json"
}
# Start each rejection case with all unrelated gates satisfied.
report amd64 ""
report arm64 ""
operator_report amd64 sha256:operator-amd64
operator_report arm64 sha256:operator-arm64
for major in 16 17 18; do
  for arch in amd64 arm64; do pg_report "$major" "$arch" ""; done
done
reject GITHUB_EVENT_NAME=pull_request
reject GITHUB_EVENT_NAME=workflow_dispatch
reject GITHUB_REPOSITORY=another/restora
reject GITHUB_REF=refs/heads/feature
reject GITHUB_REF=refs/tags/v1.0.0-rc1
reject GITHUB_REF=refs/tags/v01.0.0
reject GITHUB_SHA=0000000000000000000000000000000000000000

rm bin/reports/percona-arm64.json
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
rm bin/reports/runner-18-arm64.json
reject
cp bin/reports/runner-16-arm64.json bin/reports/runner-18-arm64.json
reject
pg_report 18 arm64 HIGH
reject
pg_report 18 arm64 ""
pg_report 17 amd64 CRITICAL
reject
pg_report 17 amd64 ""
rm bin/reports/operator-arm64.json
operator_report amd64 sha256:operator-amd64
reject
operator_report arm64 sha256:stale
reject
operator_report arm64 sha256:operator-arm64
mv bin/oci/runner-18/blobs/sha256/arm64 "$work/arm64"
reject
mv "$work/arm64" bin/oci/runner-18/blobs/sha256/arm64
for version in main 1.2.3; do
  if [[ "$version" != main ]]; then
    GITHUB_REF=refs/tags/v$version
    touch "bin/chart/restora-$version.tgz"
    echo "bin/chart/restora-$version.tgz" > bin/chart/path
  fi
  : > "$LOG"
  bash images/publish.sh
  test "$(grep -c '^copy --all --preserve-digests ' "$LOG")" = 5
  grep -Fxq "push $(cat bin/chart/path) oci://ghcr.io/madonnaz/charts" "$LOG"
  if [[ "$version" != main ]]; then
    test "$(wc -l < bin/release/oci.txt)" -eq 6
    cmp "bin/release/restora-$version.tgz" "$(cat bin/chart/path)"
    if grep -Fq 'sha-' "$LOG"; then exit 1; fi
  fi
  for image in operator: runner-percona:8.0.36- runner-postgres:16- runner-postgres:17- runner-postgres:18-; do
    imagePrefix=${image#*:}
    base="ghcr.io/madonnaz/restora-$image"
    if [[ "$version" == main ]]; then
      grep -Fq -- "docker://${base}sha-$GITHUB_SHA" "$LOG"
      grep -Fxq "tag ${base%:*}@sha256:example ${imagePrefix}main" "$LOG"
    else
      grep -Fq -- "docker://$base$version" "$LOG"
    fi
  done
done
