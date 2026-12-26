#!/usr/bin/env bash
# Produce portable CLI archives without running target binaries on the build host.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?expected a release version or sha-<commit>}
[[ "$version" =~ ^([0-9]+\.[0-9]+\.[0-9]+|sha-[0-9a-f]{40})$ ]] || exit 1
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
out="bin/dist/$version"
mkdir -p "$out"
# Keep host account details, extended attributes and AppleDouble files out of archives.
if [[ $(tar --version) == *bsdtar* ]]; then
  owners=(--uid 0 --gid 0 --uname root --gname root)
else
  owners=(--owner=0 --group=0 --numeric-owner)
fi
cp LICENSE README.md "$work/"
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    binary=restora
    if [[ "$os" == windows ]]; then binary=restora.exe; fi
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
      -ldflags "-s -w -X github.com/madonnaz/restora/internal/version.Version=$version" \
      -o "$work/$binary" ./cmd/restora
    name="restora_${version}_${os}_${arch}"
    if [[ "$version" != sha-* ]]; then
      cyclonedx-gomod bin -json -std -version "v$version" -output "$out/$name.cdx.json" "$work/$binary"
    fi
    if [[ "$os" == windows ]]; then
      zip -Xqj "$work/$name.zip" "$work/$binary" "$work/LICENSE" "$work/README.md"
      mv "$work/$name.zip" "$out/"
    else
      COPYFILE_DISABLE=1 tar --format=ustar "${owners[@]}" -czf "$out/$name.tar.gz" -C "$work" "$binary" LICENSE README.md
    fi
  done
done
cd "$out"
files=(restora_*.tar.gz restora_*.zip)
if [[ "$version" != sha-* ]]; then files+=(restora_*.cdx.json); fi
if command -v sha256sum >/dev/null; then
  sha256sum "${files[@]}" > SHA256SUMS
else
  shasum -a 256 "${files[@]}" > SHA256SUMS
fi
