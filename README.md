<h1><img src="assets/restora.png" width="60" alt="" align="middle"> Restora</h1>

**In Restora We Trust**

[![CI](https://github.com/madonnaz/restora/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/madonnaz/restora/actions/workflows/ci.yml)
[Apache 2.0](LICENSE) · [Changelog](CHANGELOG.md) · [Get help](SUPPORT.md) · [Agent guide](site/public/agents.md) · [llms.txt](site/public/llms.txt)

Restora tests PostgreSQL backups by restoring them in a temporary instance, running data checks and recording the exact artifact and outcome. You can point it at existing S3 dumps with read-only credentials or ask it to create custom-format backups. The Kubernetes operator and standalone CLI share the storage and PostgreSQL code.

[Website](https://madonnaz.github.io/restora/) · [Quick start](https://madonnaz.github.io/restora/docs.html) · [Releases](https://github.com/madonnaz/restora/releases)

The Kubernetes API is `restora.sh/v1alpha1`. Build locally or use [container images](#container-images) from a successful GitHub Actions run.

[Configuration examples](examples/README.md) · [Helm chart](charts/restora/README.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

Experimental [Percona Server for MySQL verification](examples/percona.md) uses a separate, opt-in runner for full, compressed XtraBackup 8.0 copies and [single-database MySQL SQL dumps](examples/mysql.md). The published PostgreSQL images do not include Percona tools.

## Diagnose a failed check offline

An S3 upload can be seconds old while the newest order is three days old. Compare the synthetic [passing report](site/public/report-recent.json) with the [stale report](site/public/report-stale.json). The latter reached the checking stage and failed on `results[0].reason` with `DataTooOld`. Inspect the JSON locally or give a coding agent the [quick reference](site/public/agents.md) and a synthetic report. No cluster or cloud credentials are needed.

```sh
make build
bin/restora report --input site/public/report-stale.json --format html > bin/stale.html
```

## Recovery readiness in v0.3.0

Use [the v0.3.0 guide](examples/readiness.md) to set per-policy recovery objectives, check readiness from CI, review history offline and configure PostgreSQL extension images. Upgrade CRDs and reverify older backups before relying on automatic selection. Historical checks without a matching rules digest no longer qualify in Kubernetes.

```sh
make build
bin/restora gate -n backups --policy payments --output json
bin/restora history -n backups --policy payments --since 30d --format html > history.html
```

## Where to start

| Goal | First step |
| --- | --- |
| Test without cloud credentials | [Run a disposable Docker recovery](#try-it-locally) |
| Check an S3 dump once | [Use the standalone CLI](#use-an-existing-backup) |
| Schedule checks in Kubernetes | [Install the chart](#install-from-ghcr) and [configure read-only storage](examples/README.md#verify-existing-backups) |
| Create and manage backups | [Review the managed policy](examples/managed.yaml) |
| Investigate a failed check | [Troubleshooting](SUPPORT.md#when-a-verification-fails) |

## Try it locally

Run the [PostgreSQL 17 failure lab](examples/failure-lab/README.md) with `make test-failures` to compare restore-only results against explicit data checks and test recovery selection after failed rechecks.

Use Go 1.26.12 or later, Make, Bash, Docker, OpenSSL, jq, shasum and Python 3. The Kubernetes tests also use kubectl and Helm. Run from the repository root.

```sh
make check
make e2e-standalone PG=17
make e2e-kind
```

- `make check` generates the five CRDs, starts a temporary Kubernetes 1.35 API server and etcd for admission tests, and runs Go tests, vet and chart tests. The first run downloads test tools.
- `make e2e-standalone` creates disposable PostgreSQL and HTTPS MinIO containers. It exercises backup, listing, inspection, verification and recovery. A simulated timeout checks that an interrupted verification invalidates an earlier success. Set `PG=16`, `17` or `18`.
- `make e2e-kind` builds images and creates a single-node kind cluster with a private kubeconfig. It installs the chart, runs the [test policy](test/kind/policy.yaml), checks 1,000 restored rows and a table whose data was excluded, rejects a second restore, verifies an external SQL gzip dump and compares simulated and actual retention. Finally, it changes one byte of a managed dump and checks that the failed verification revokes its previous success. The script removes its cluster on exit. It needs a Docker version supporting `docker save --platform`.

## Use an existing backup

Build the CLI and the runner matching the source major version. Standalone verification needs Docker and AWS SDK credentials with read access to the object. Supply a trusted expected SHA-256 with `--sha256` when available.

```sh
make build images PG=17
bin/restora verify --from s3://example-bucket/payments/backup.sql.gz \
  --format pg_dump_plain --compression gzip --postgres-version 17 \
  --region us-east-1 --runner-image restora-runner:17-dev
```

For scheduled checks, adapt the [existing backup policy](examples/existing-postgres.yaml). Its checksum setting requires a matching sidecar. Use the [read-only storage example](examples/storage-readonly.yaml) in the same namespace. The example uses a wildcard, so grant permission to list the prefix as well as read the matching objects. Verification is opt-in. The external source never participates in Restora deletion.

## Read-only diagnostics and restore plans

Use Restora v0.2.0 or later. Run `make build` for the local examples below.

```sh
bin/restora doctor -n backups --policy payments
bin/restora doctor --from s3://example-bucket/legacy/payments/ --region eu-central-1 \
  --match '*.sql.gz' --min-age 15m --max-age 24h --require-checksum \
  --postgres-version 17 --format pg_dump_plain --compression gzip

bin/restora restore --plan -n backups --policy payments
bin/restora restore --plan --from s3://example-bucket/managed/ --region eu-central-1 \
  --latest-verified --output json
```

With a policy, `doctor` reads Kubernetes readiness, storage status, scratch configuration and verification history. It returns nonzero for unknown, outdated or unhealthy readiness. It never requests Secrets. For a live check, use `--from` with local AWS credentials and a manifest, external key or prefix plus `--match`. The selector uses the operator's glob, age and checksum rules. It shows counts for unmatched, too young and eligible objects. A stale selection returns nonzero. Use `--checksum-suffix` for a custom SHA-256 sidecar. Missing required sidecars fail the check.

Standalone diagnostics check local Docker image availability without pulling and compare temporary disk space with object size. For xbcloud the object is the inventory. Allow additional space for chunks, expansion and the database. Add `--deep` to stream the full backup, check its header and compare a supplied SHA-256. SQL dialect, database compatibility and recoverability require a real verification. Metadata access alone cannot prove download permissions.

A restore plan reads metadata without opening a target connection, downloading the archive or creating a Restore. Kubernetes selects the latest eligible managed backup using live verification records. Use the returned manifest URI with standalone `restore --plan --from` for resolved exclusions and S3 verification history. The histories are independent. Execution selects again and requires the standard target and confirmation. A plan reserves nothing.

## Offline HTML reports

Build the CLI from this checkout with `make build`. The report command is included in v0.2.0. It writes one self-contained HTML file to stdout, with no server, scripts or external fonts. Use your browser to open or print it. Keep reports private because object paths, check results and values may contain sensitive data.

```sh
# Last attempt recorded by this policy, including failed or in-progress attempts
bin/restora report -n backups --policy payments --latest --format html > payments.html

# Most recently created Verification in the namespace, or a specific one
bin/restora report -n backups --latest > latest.html
bin/restora report -n backups --verification "$VERIFICATION_NAME" > check.html

# Export a portable RestoraVerificationReport (schemaVersion 1)
bin/restora report -n backups --policy payments --latest --format json > payments.json
bin/restora report --input payments.json > payments.html

# Render saved JSON without cluster or storage access
bin/restora report --input receipt.json > report.html
kubectl -n backups get verification "$VERIFICATION_NAME" -o json | bin/restora report --input - > check.html
```

Policy selection reads the policy status and checks the referenced Verification UID. A missing or replaced attempt fails the export. Namespace selection requires list access and rejects ties. For a known name, only get access to that Verification is required. The report shows the last verified copy separately when the policy provides it. An export never starts a Job or changes verification status. Exit code zero means the report was rendered, even if the recorded verification failed.

For standalone Docker verification, append `--output html > report.html` to the [S3 verification command](#use-an-existing-backup). This preserves the verification exit code, including failed checks. To retain machine-readable evidence, use `--output json > receipt.json` instead and render that JSON with `report --input` in a separate step. Input is limited to 8 MiB. Cluster CLI summary rows are not full Verification objects.

Only recorded timings are shown. Download time includes checksum computation. A computed digest alone does not establish a match against a trusted checksum. Object age uses S3 modification time at the start of the attempt, which may differ from the database snapshot age. Older receipts may only have sandbox timing. Truncated results keep their totals. An exported report is a snapshot, not an authorization to restore.

## Monitoring and notifications

The community operator exposes Prometheus metrics. Enable `monitoring.enabled` in Helm for a ServiceMonitor and alert rules. A Grafana dashboard and Alertmanager delivery to Slack, Telegram or a webhook are optional. See the [monitoring guide](charts/restora/MONITORING.md) and [example values](charts/restora/monitoring-values.yaml).

## CLI downloads

For tagged builds, see [GitHub Releases](https://github.com/madonnaz/restora/releases) and the [installation and signature verification guide](release/README.md). From a trusted release checkout, use `bash install.sh vX.Y.Z` with the exact published tag on Linux or macOS. Each release includes checksums signed with Cosign and CycloneDX SBOMs.

Download the `restora-cli-<commit>` artifact from a [workflow run](https://github.com/madonnaz/restora/actions/workflows/ci.yml). It contains Linux, macOS (Darwin) and Windows archives for AMD64 and ARM64. Extract the artifact and run `sha256sum --check SHA256SUMS` or `shasum -a 256 -c SHA256SUMS` in the archive directory. Extract the archive for your platform and run `restora version`. Artifacts expire after 14 days.

## Container images

Pull requests and pushes to `main` run the Go tests, race detector, generated file checks, Helm tests and end-to-end recovery tests. Manual runs only test and build. After all checks pass, pushes to `main` and stable version tags such as `v0.3.0` publish Linux images for AMD64 and ARM64 to GHCR.

| Image | Main branch | Example release |
| --- | --- | --- |
| `ghcr.io/madonnaz/restora-operator` | `main` | `0.3.0` |
| `ghcr.io/madonnaz/restora-runner-postgres` | `16-main` | `16-0.3.0` |
| `ghcr.io/madonnaz/restora-runner-postgres` | `17-main` | `17-0.3.0` |
| `ghcr.io/madonnaz/restora-runner-postgres` | `18-main` | `18-0.3.0` |
| `ghcr.io/madonnaz/restora-runner-percona` | `8.0.36-main` | `8.0.36-0.3.0` |

PostgreSQL runners use Alpine 3.24 packages for the server, clients and contrib extensions. The sandbox uses the C locale. Test databases with locale-specific collations or external extensions for compatibility before adoption.

CI tests PostgreSQL 16, 17, 18 and Percona recovery on native AMD64 and ARM64 hosts. Before publication, Trivy scans both architectures of all five images. Every database runner must have complete OS and Go reports with zero HIGH or CRITICAL findings, including findings without a fix. PostgreSQL reports must include the matching server and client packages. A failed gate blocks all images and the chart. The operator also blocks publication on fixable CRITICAL findings. CI retains JSON reports for 14 days.

For a specific main build, copy the tags from the [workflow summary](https://github.com/madonnaz/restora/actions/workflows/ci.yml). The operator uses `sha-<full-commit>` and the runners use `<version>-sha-<full-commit>`, where the version is the PostgreSQL major or `8.0.36` for Percona. Use matching revisions for the operator and runners.

## Install from GHCR

The workflow publishes the Helm chart after the images. Copy the exact chart version from the workflow summary. Main builds use a prerelease chart version and select images by commit. A tag such as `v0.3.0` produces chart and image version `0.3.0`. The chart includes all five CRDs. Follow the [chart notes](charts/restora/README.md) for CRD upgrades and namespace permissions.

```sh
helm upgrade --install restora oci://ghcr.io/madonnaz/charts/restora \
  --version "$CHART_VERSION" --namespace backups --create-namespace
```

To try a main build from a checkout with access to the packages, run

```sh
make generate
revision="sha-$(git rev-parse HEAD)"
helm upgrade --install restora charts/restora --namespace backups --create-namespace \
  --set-string image.tag="$revision" \
  --set-string runnerImage="ghcr.io/madonnaz/restora-runner-postgres:%s-$revision"
```

## Install from source

Run `make generate` before installing or packaging the [chart](charts/restora/README.md). Build the operator and versioned runners with `make images PG=17` and repeat for each required major. Load the images on every test node or point Helm at a registry you control. Automatic version discovery and storage probes use the 17 runner.

```sh
helm upgrade --install restora charts/restora --namespace backups --create-namespace \
  --set image.repository=restora-operator --set image.tag=dev \
  --set-string 'runnerImage=restora-runner:%s-dev'
```

By default the operator watches only the release namespace. Apply CRD updates separately on upgrades. Restrict resource authors, Secrets, roles, endpoints and network access before using shared infrastructure. Treat policy authors as trusted. A runner Job can mount permitted namespace Secrets. Use a disposable environment for untrusted dumps.

After configuring [managed storage and the payments policy](examples/README.md#managed-backups), use the following commands. The recovery Secret must point to a dedicated empty database.

```sh
bin/restora backup -n backups --policy payments --wait-verified
bin/restora list -n backups --policy payments
bin/restora restore -n backups --policy payments --latest-verified \
  --target-url-secret recovery-db --wait
```

Inspect `lastBackupAttempt`, `lastSuccessfulBackup`, `lastVerificationAttempt` and `lastVerifiedBackup` in the policy status separately. Review the selected Verification for checks and restore time. For recovery without Kubernetes, see the [standalone example](test/standalone/run.sh). Native backup and recovery require matching PostgreSQL client tools.

## Boundaries

- Permanent recovery is for trusted checksum-verified custom archives. Owners and ACLs are excluded. Investigate an unknown restore outcome before making another attempt.
- Use bucket lifecycle rules or enable managed retention explicitly. Deletion requires both `retention.enabled: true` and `retention.dryRun: false`. Omit `dryRun` to preview. Upgrade CRDs before the operator and review existing policies before allowing deletion. A partial deletion can leave a copy quarantined as `PruneFailed`. Inspect the remaining objects manually. A pin cannot undo a deletion already in progress. For unversioned objects, prune reads the protected copies to verify their checksums before deleting candidates. Budget for those reads.
- If a standalone check times out after resolving a managed manifest, Restora attempts to write a failure report. A process crash or storage outage can leave the S3 catalog stale. Recheck the copy before recovery if the last operation was interrupted. Kubernetes status and S3 reports are separate records.
- External policies may recheck an unchanged artifact even with `skipAlreadyVerified`. Cluster sandbox credentials injected by workload identity webhooks may require additional configuration. Test these integrations before rollout.

## License

Restora is licensed under the [Apache License, Version 2.0](LICENSE).
