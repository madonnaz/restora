<h1><img src="assets/restora.png" width="60" alt="" align="middle"> Restora</h1>

**In Restora We Trust**

Restora tests PostgreSQL backups by restoring them in a temporary instance, running data checks and recording the exact artifact and outcome. You can point it at existing S3 dumps with read-only credentials or ask it to create custom-format backups. The Kubernetes operator and standalone CLI share the storage and PostgreSQL code.

This is a development build of the PostgreSQL MVP. The API is `restora.sh/v1alpha1`. Build the images locally. The registry names in the chart are placeholders for a future release.

[Configuration examples](examples/README.md) · [Helm chart](charts/restora/README.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

## Try it locally

Use Go 1.26.5 or later, Make, Bash, Docker, OpenSSL and Python 3. The Kubernetes tests also use kubectl and Helm. Run from the repository root.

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
  --target-url-secret recovery --wait
```

Inspect `lastBackupAttempt`, `lastSuccessfulBackup`, `lastVerificationAttempt` and `lastVerifiedBackup` in the policy status separately. Review the selected Verification for checks and restore time. For recovery without Kubernetes, see the [standalone example](test/standalone/run.sh). Native backup and recovery require matching PostgreSQL client tools.

## Boundaries

- Permanent recovery is for trusted checksum-verified custom archives. Owners and ACLs are excluded. Investigate an unknown restore outcome before making another attempt.
- Use bucket lifecycle rules or enable managed retention explicitly. Start with `retention.dryRun: true`. A partial deletion can leave a copy quarantined as `PruneFailed`. Inspect the remaining objects manually. A pin cannot undo a deletion already in progress. For unversioned objects, prune reads the protected copies to verify their checksums before deleting candidates. Budget for those reads.
- If a standalone check times out after resolving a managed manifest, Restora attempts to write a failure report. A process crash or storage outage can leave the S3 catalog stale. Recheck the copy before recovery if the last operation was interrupted. Kubernetes status and S3 reports are separate records.
- External policies may recheck an unchanged artifact even with `skipAlreadyVerified`. Cluster sandbox credentials injected by workload identity webhooks may require additional configuration. Test these integrations before rollout.

## License

Restora is licensed under the [Apache License, Version 2.0](LICENSE).
