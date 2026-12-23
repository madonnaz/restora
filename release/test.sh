#!/usr/bin/env bash
# Exercise packaging and installer failure paths without network or OIDC.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GITHUB_SHA GITHUB_REF=refs/tags/v1.2.3 GITHUB_REPOSITORY=madonnaz/restora GITHUB_EVENT_NAME=push
GITHUB_SHA=$(git rev-parse HEAD)
export GIT_DIR="$(git rev-parse --absolute-git-dir)"
mkdir -p "$work/images" "$work/release" "$work/tools" "$work/bin/release"
cp images/version.sh "$work/images/"
cp release/{prepare,sign}.sh "$work/release/"
cp install.sh "$work/"
cd "$work"
export PATH="$work/tools:$PATH" RESTORA_INSTALL_DIR="$work/out" MOCK="$work"
cat >tools/cosign <<'STUB'
#!/usr/bin/env bash
set -eu
echo "$*" >> "$MOCK/log"
case "$1" in
  sign) test "$2" = --yes ;;
  sign-blob) test "$3" = --bundle; touch "$4" ;;
  verify|verify-blob)
    [[ "$*" == *"https://github.com/madonnaz/restora/.github/workflows/ci.yml@refs/tags/v1.2.3"* ]] || exit 1
    [[ "$*" == *"https://token.actions.githubusercontent.com"* ]] || exit 1
    test -z "${REJECT_SIGNATURE:-}" ;;
  *) exit 2 ;;
esac
STUB
cat >tools/curl <<'STUB'
#!/usr/bin/env bash
set -eu
while [[ "$1" != https://* ]]; do shift; done
[[ "$1" == https://github.com/madonnaz/restora/releases/download/v1.2.3/* ]] || exit 1
cp "$MOCK/bin/assets/${1##*/}" "$3"
STUB
chmod +x tools/*
cli=bin/dist/1.2.3
mkdir -p "$cli"
printf '#!/bin/sh\necho 1.2.3\n' > restora
bom='{"bomFormat":"CycloneDX","components":[{"name":"test"}]}'
for arch in arm64 amd64; do
  for os in linux darwin windows; do
    base="$cli/restora_1.2.3_${os}_$arch"
    echo "$bom" > "$base.cdx.json"
    if [[ "$os" == windows ]]; then touch "$base.zip"; else tar czf "$base.tar.gz" restora; fi
  done
  for image in operator runner-16 runner-17 runner-18 percona; do
    echo "$bom" > "bin/release/$image-$arch.cdx.json"
  done
done
(cd "$cli" && sha256sum restora_* > SHA256SUMS)
touch bin/release/restora-1.2.3.tgz
i=0
for name in restora-runner-percona restora-runner-postgres restora-runner-postgres restora-runner-postgres restora-operator charts/restora; do
  i=$((i+1))
  printf 'ghcr.io/madonnaz/%s@sha256:%064d\n' "$name" "$i" >> bin/release/oci.txt
done
if GITHUB_REF=refs/heads/main bash release/prepare.sh; then exit 1; fi
cp bin/release/oci.txt refs
echo 'ghcr.io/other/package' >> bin/release/oci.txt
if bash release/prepare.sh >/dev/null 2>&1; then exit 1; fi
rm -rf bin/assets
mv refs bin/release/oci.txt
bash release/prepare.sh >/dev/null
test "$(wc -l < bin/assets/SHA256SUMS)" -eq 25
if GITHUB_EVENT_NAME=pull_request bash release/sign.sh; then exit 1; fi
test ! -e log
bash release/sign.sh >/dev/null
test "$(grep -c '^sign ' log)" -eq 6
test "$(grep -c '^verify ' log)" -eq 6
if bash install.sh v01.2.3 >/dev/null 2>&1; then exit 1; fi
if REJECT_SIGNATURE=1 bash install.sh v1.2.3 >/dev/null 2>&1; then exit 1; fi
test ! -e out/restora
bash install.sh v1.2.3
cmp restora out/restora
for f in bin/assets/*.tar.gz; do echo bad >> "$f"; done
if bash install.sh v1.2.3 >/dev/null 2>&1; then exit 1; fi
cmp restora out/restora
