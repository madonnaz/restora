# Changelog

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
