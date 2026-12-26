# Configuration examples

See [recovery readiness](readiness.md) for rule changes, objectives, runner profiles, SQL checks, history and the deployment gate.

For logical dumps, see [MySQL verification](mysql.md). For physical MySQL backups, see [Percona Server verification](percona.md). The workflows below use PostgreSQL.

Use the [installation instructions](../README.md#install-from-source) first. These examples target the `backups` namespace. Choose one workflow. Applying every file would schedule jobs and request restores.

Replace the bucket names, regions, database identifiers, table checks and schedules for your environment. Keep real credentials out of Git. Provision the referenced Secrets through your normal secret manager. The S3 examples use `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and optionally `AWS_SESSION_TOKEN`.

## Verify existing backups

Use [read-only storage](storage-readonly.yaml) with the `s3-reader` Secret. Limit its permissions to listing the relevant prefix and reading objects and their checksum files. Include version reads if you pin object versions. This workflow needs no connection to the source database.

The [existing backup policy](existing-postgres.yaml) searches under `legacy/payments/` for PostgreSQL 17 plain SQL gzip dumps. A file named `backup.sql.gz` requires a matching `backup.sql.gz.sha256`. Files younger than 15 minutes are ignored. A copy older than 24 hours fails the freshness requirement even if it restores successfully. The example checks for `public.orders` on creation and daily at 06:00 UTC.

After editing both manifests, run

```sh
kubectl apply -f examples/storage-readonly.yaml
kubectl apply -f examples/existing-postgres.yaml
kubectl -n backups get backuppolicy legacy-payments -o yaml
kubectl -n backups get verifications
```

For a manual recheck use `bin/restora verify -n backups --policy legacy-payments --wait`. Replace the example check with a condition that would catch missing or stale data in your application.

## Managed backups

The [managed storage](storage.yaml) uses the `s3-credentials` Secret and a dedicated `managed/` prefix. Grant list, read, upload and multipart permissions. The [payments policy](managed.yaml) adds `payments/` to that prefix. It uses PostgreSQL 17, the `username` and `password` keys of `payments-db`, and the `ca.crt` key of `payments-ca` for TLS verification.

The sample excludes a schema, a table and selected table data. Its scope is **partial**. Remove the filters for a full database dump. The backup and verification schedules use Europe/Warsaw time. Retention starts in dry-run mode.

```sh
kubectl apply -f examples/storage.yaml
kubectl apply -f examples/managed.yaml
bin/restora backup -n backups --policy payments --wait-verified
kubectl -n backups get backuppolicy payments -o yaml
```

Review `status.retention` before granting deletion permissions or disabling dry-run. An independent S3 lifecycle rule can expire pinned copies.

| Alternative | When to use it |
| --- | --- |
| [Inline storage](inline.yaml) | A single scheduled policy with the source URL in `simple-db` under `DATABASE_URL`. |
| [Manual policy](manual.yaml) | On-demand backups with shared storage and the URL in `ci-db`. No cron schedule. |
| [Pinned Backup](backup.yaml) | Preserve a named copy of the payments database before a migration. |
| [Verification](verification.yaml) | Choose one YAML document to test a policy, a named backup or a specific external archive. |

For URL-based connections, set `sslmode` explicitly. PostgreSQL TLS defaults to disabled when no mode is supplied.

## Read the result

Compare the latest attempt with the latest successful backup and the latest verified copy. Inspect the Verification for the object URI, checksum status, timings, summary and warnings. A successful check of a partial archive only covers the included objects. The [manifest](manifest.json) and [runner result](result.json) illustrate the stored metadata and a failed check.

## Recover to an empty database

Use an isolated, empty target with no other writers. Set the recovery URL in the `DATABASE_URL` key of `recovery-db`. Treat restore requests as writes. Review the selected database and archive before submitting them.

- [Latest verified restore](restore.yaml) selects a verified managed backup from the payments policy.
- [External restore](restore-external.yaml) accepts a trusted PostgreSQL custom archive. Replace the sample path and SHA-256 with independently verified values. Use `kubectl create` because the manifest uses `generateName`.

For SQL and SQL gzip files use isolated verification only. If a restore ends in `OutcomeUnknown`, inspect the target and the recovery guard before deciding how to proceed. Avoid submitting a second restore to that database.
