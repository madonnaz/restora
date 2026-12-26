# Changelog

## v0.3.0

### Upgrade from v0.2.0

Apply the new CRDs before upgrading the operator. Use matching runners and CLI.
Older verification records remain visible but cannot authorize automatic recovery.
[Recheck each policy](examples/readiness.md) and review the selected copy before relying on it.

### Changes

- Exclude host ownership and macOS metadata from CLI archives and check their contents in CI.
- Distinguish restore-only passes, measured check results and unknown coverage in CLI tables and HTML. JSON schema versions and successful restore-only exit codes are unchanged.
- Require the matching checks digest from standalone runners when rules are supplied. Update custom runners before using the new CLI.
- Add a [PostgreSQL failure lab](examples/failure-lab/README.md) with independent SQL checks and recovery selection tests.
- Add [offline diagnosis examples](site/public/agents.md) with five synthetic JSON and HTML report pairs and a [documentation index](site/public/llms.txt).
- Reject empty objective blocks and PostgreSQL runner profiles on Percona policies during admission. Block readiness checks with missing or future evidence timestamps.
- Protect both historical and currently eligible verified copies during retention. Revalidate live backup and storage identities when selecting recovery evidence.
- Fail the deployment gate on unresolved verification or storage status.
- Report the latest observed timestamp for PostgreSQL data freshness and reject future timestamps.
- Require current verification rules for automatic Kubernetes recovery. Reverify existing copies after the CRD and operator upgrade. Standalone selection supports explicit check matching with `--checks`.
- Add [recovery objectives, a multi-policy gate and verification history](examples/readiness.md) with local JSON input and offline HTML export.
- Add optional anomaly warnings, an objective alert, PostgreSQL runner profiles, progress on stderr and recovery diagnostics.

## v0.2.0

Upgrade the CRDs before upgrading the operator and use matching runner images. Jobs with data checks must report the digest of the executed rules. MySQL support remains experimental and covers verification only.

- Preview managed recovery with `restore --plan`. Diagnose Kubernetes readiness or preview S3 selection and check local prerequisites with `doctor`.
- Export versioned JSON verification reports and render them offline.
- Verify single-database MySQL SQL and gzip dumps in the opt-in Percona runner.
- Export offline HTML reports for Kubernetes Verification objects and standalone verification receipts. Standalone verification can also write HTML directly.
- Reject ambiguous checks files and mismatched runner results. Run logical MySQL checks under a separate read-only account.

## v0.1.0

### First release

- Verify existing PostgreSQL 16, 17 and 18 backups from S3 with read-only credentials. Check object freshness, restore in a temporary database and run data checks.
- Schedule managed PostgreSQL custom archives and verification independently. Preview retention before enabling deletion.
- Run a Kubernetes operator or use the standalone CLI with Docker. Recover a trusted custom archive into an empty PostgreSQL database.
- Monitor operations with Prometheus, Grafana and optional Alertmanager notifications.
- Experimentally verify full compressed Percona Server 8.0.36 XtraBackup copies in xbstream and xbcloud formats.

### Limits

The Kubernetes API is v1alpha1. Verification is opt-in. PostgreSQL verification does not validate owners, grants or point-in-time recovery. Percona support excludes incremental or encrypted copies, backup creation and permanent restores. Test recovery on disposable infrastructure before adoption.

See [installation and signature verification](release/README.md) and [operating boundaries](SECURITY.md).
