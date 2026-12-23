#!/usr/bin/env bash
set -euo pipefail
version=$(bash images/version.sh)
[[ "$GITHUB_EVENT_NAME" == push && "$GITHUB_REPOSITORY" == madonnaz/restora ]] || exit 1
[[ "$GITHUB_REF" == "refs/tags/v$version" && "$GITHUB_SHA" == "$(git rev-parse HEAD)" ]] || exit 1
identity="https://github.com/$GITHUB_REPOSITORY/.github/workflows/ci.yml@$GITHUB_REF"
verify=(--certificate-identity "$identity" --certificate-oidc-issuer https://token.actions.githubusercontent.com)
cd bin/assets
test "$(cat COMMIT)" = "$GITHUB_SHA"
sha256sum --check SHA256SUMS
while IFS= read -r ref || [[ -n "$ref" ]]; do
  cosign sign --yes "$ref" </dev/null
  cosign verify "${verify[@]}" "$ref" </dev/null >/dev/null
done < oci.txt
cosign sign-blob --yes --bundle SHA256SUMS.sigstore.json SHA256SUMS
cosign verify-blob "${verify[@]}" --bundle SHA256SUMS.sigstore.json SHA256SUMS
