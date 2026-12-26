# Restora releases

## Install the CLI

Select the exact published tag from [GitHub Releases](https://github.com/madonnaz/restora/releases). These examples target `v0.3.0` once published. For earlier builds use the documentation at the corresponding Git tag. Linux and macOS users need Bash, curl, tar, sha256sum or shasum, and [Cosign 3](https://docs.sigstore.dev/cosign/system_config/installation/).

From a trusted checkout of that tag, run the following command.

```sh
bash install.sh v0.3.0
```

The installer selects AMD64 or ARM64, verifies the signature on the checksum list and checks the archive digest before extracting the CLI. It checks the binary version and replaces the previous executable only after those checks succeed. The default destination is `$HOME/.local/bin/restora`. Add that directory to PATH or set `RESTORA_INSTALL_DIR` to another writable directory. No sudo is required.

For Windows, download the ZIP for your CPU, `SHA256SUMS` and `SHA256SUMS.sigstore.json` from the same release. With Cosign 3 installed, run this in PowerShell in a clean download directory. Choose `arm64` for Windows on ARM.

```powershell
$tag = 'v0.3.0'
$arch = 'amd64'
$archive = "restora_$($tag.Substring(1))_windows_$arch.zip"
cosign verify-blob --certificate-oidc-issuer https://token.actions.githubusercontent.com --certificate-identity "https://github.com/madonnaz/restora/.github/workflows/ci.yml@refs/tags/$tag" --bundle SHA256SUMS.sigstore.json SHA256SUMS
if ($LASTEXITCODE -ne 0) { throw 'Signature verification failed' }
$hash = (Get-FileHash $archive -Algorithm SHA256).Hash.ToLowerInvariant()
if ((Get-Content SHA256SUMS) -cnotcontains "$hash  $archive") { throw 'Checksum mismatch' }
Expand-Archive $archive -DestinationPath .\restora-cli
.\restora-cli\restora.exe version
```

## Verify a release

Download all assets into an empty directory. The signed list covers six CLI archives, their six CycloneDX SBOMs, ten image SBOMs, the chart archive, the source commit in `COMMIT` and the six OCI references in `oci.txt`. Image SBOMs are per architecture. The signatures cover the multi-platform indexes and the Helm OCI manifest.

```bash
set -euo pipefail
tag=v0.3.0
issuer=https://token.actions.githubusercontent.com
identity="https://github.com/madonnaz/restora/.github/workflows/ci.yml@refs/tags/$tag"
cosign verify-blob --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" \
  --bundle SHA256SUMS.sigstore.json SHA256SUMS
sha256sum --check SHA256SUMS
while IFS= read -r ref; do
  cosign verify --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" "$ref" </dev/null
done < oci.txt
```

Use `shasum -a 256 -c SHA256SUMS` if sha256sum is unavailable. Follow the [chart notes](../charts/restora/README.md) for CRD upgrades. The chart uses versioned image tags. For immutable deployment, configure digest references where supported and enforce signature verification at admission.

## Install or upgrade the verified chart

For a fresh test installation, run `helm install restora "./restora-${tag#v}.tgz" --namespace backups --create-namespace --wait` after verification. Check the Kubernetes context first.

For an existing v0.2.0 deployment, keep a copy of the previous chart and reviewed values. Allow running operations to finish. Review custom runner images and update pinned tags, including any opt-in Percona image. Use the same namespace and release name as the existing deployment. CRDs affect every namespace in the cluster.

```bash
set -euo pipefail
chart=./restora-0.3.0.tgz
kubectl config current-context
helm show crds "$chart" | kubectl apply --dry-run=server -f -
helm template restora "$chart" -n backups -f values.yaml > rendered.yaml
```

These commands assume stock CRDs installed by Helm from Restora chart v0.2.0. Review the live definitions against the previous chart and inspect the new schemas before applying. If a GitOps controller manages CRDs or you have local schema edits, reconcile the change through that owner instead.

This procedure uses client-side apply with a server dry run. Server-side apply can conflict with Helm's ownership of `spec.versions`. Do not force ownership. A first client-side apply may warn that it will add the last-applied configuration annotation. Review the context, permissions, images and rendered manifests. Protect local values and rendered files.

```bash
helm show crds "$chart" | kubectl apply -f -
helm upgrade restora "$chart" -n backups -f values.yaml --wait
```

Follow the [reverification steps](../examples/readiness.md) for each policy. An older success remains in history but cannot authorize automatic recovery. If the upgrade fails, pause further operations and inspect operator logs and events. Helm rollback does not revert CRDs. Never delete CRDs as a rollback step, since that removes the custom resources.

## Maintainers

For an optional migration check, run `make test-upgrade` in a checkout with the v0.2.0 tag. This applies both CRD versions to a temporary API server and verifies that the policy, new objectives and original verification survive the upgrade. CI uses a fresh kind cluster to test installation, revalidation and recovery with the current operator.

1. Review the intended commit on main, test recovery on representative data and confirm the green CI run. Protect stable tags and workflow changes in repository settings. Restrict tag creation to trusted maintainers.
2. Push a new stable tag matching `vMAJOR.MINOR.PATCH` on that commit. This is the publication trigger. Branch pushes, pull requests and manual workflow runs cannot create GitHub Releases. The tag version overrides the chart version, app version and CLI version. Prerelease tags and numeric components with leading zeroes are unsupported.
3. CI checks the commit ancestry and existing releases, runs the normal tests and vulnerability gates, then publishes GHCR images and the chart. Versioned images leave the main build's SHA tags untouched. The release job signs OCI digests and SHA256SUMS with GitHub OIDC, verifies them and creates the GitHub Release. It uses `release/notes/<tag>.md` when the file exists and has content. Otherwise GitHub generates the notes. No long-lived signing key is needed.
4. Verify the assets and OCI references above. The experimental Percona runner remains opt-in.

Registry uploads, signing and GitHub Releases are separate operations. A failed run can leave OCI tags or a draft behind. Inspect the run and existing assets before retrying. Never move a published tag. A published version requires a new patch release for corrections. A failed signing check stops GitHub Release creation.

Run `bash release/test.sh` for offline fixture tests of packaging, signing arguments and installation. The tests use doubles for Cosign and curl. Only a trusted tag run exercises the live OIDC signer and registry.

## Rehearse a public installation

Use Docker, Go, jq, OpenSSL, Helm and kubectl. From the repository root, pass the exact dev chart version of the candidate commit from a green main run.

```sh
bash release/smoke.sh "$CHART_VERSION"
```

This creates a new kind cluster with its own kubeconfig, pulls the chart with an empty registry configuration, waits for the operator, checks five CRDs and validates the example storage and policy through server-side dry run. The cluster is deleted on exit. No S3 credentials are needed. Run `make e2e-kind` separately to test recovery with synthetic data.

Before tagging, update the changelog with the intended version, review known limitations and verify the site links. Check that the release tag points at the reviewed main commit. After publication, repeat the smoke test with the stable chart version, verify all signed assets as above and confirm the CLI version from a clean installation.
