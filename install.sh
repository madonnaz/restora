#!/usr/bin/env bash
# Install an explicitly selected stable version without root privileges.
set -euo pipefail
tag=${1:-}
number='(0|[1-9][0-9]*)'
if [[ $# != 1 || ! "$tag" =~ ^v$number\.$number\.$number$ ]]; then
  echo 'Usage: bash install.sh vMAJOR.MINOR.PATCH' >&2
  exit 2
fi
case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo 'Download the Windows ZIP from GitHub Releases.' >&2; exit 2 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo 'Unsupported architecture' >&2; exit 2 ;;
esac
command -v cosign >/dev/null || { echo 'Install Cosign 3 before running this installer.' >&2; exit 1; }
dest=${RESTORA_INSTALL_DIR:-"$HOME/.local/bin"}
mkdir -p "$dest"
work=$(mktemp -d "$dest/.restora.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
base="https://github.com/madonnaz/restora/releases/download/$tag"
archive="restora_${tag#v}_${os}_$arch.tar.gz"
for asset in SHA256SUMS SHA256SUMS.sigstore.json "$archive"; do
  curl --proto '=https' --proto-redir '=https' --fail --silent --show-error --location --retry 3 "$base/$asset" -o "$work/$asset"
done
(
  cd "$work"
  cosign verify-blob --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity "https://github.com/madonnaz/restora/.github/workflows/ci.yml@refs/tags/$tag" \
    --bundle SHA256SUMS.sigstore.json SHA256SUMS
  awk -v file="$archive" '$2==file {print; n++} END {exit n!=1}' SHA256SUMS > selected
  if command -v sha256sum >/dev/null; then sha256sum -c selected; else shasum -a 256 -c selected; fi
  tar -xOzf "$archive" restora > restora
  chmod 755 restora
  test "$(./restora version)" = "${tag#v}"
)
test ! -d "$dest/restora"
mv -f "$work/restora" "$dest/restora"
echo "Installed Restora $tag in $dest/restora"
