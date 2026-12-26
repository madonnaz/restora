# Recovery readiness in v0.3.0

Build the CLI with `make build`. Upgrade the [CRDs and operator](../charts/restora/README.md) together and use matching runner builds. Test changes in a disposable namespace first.

## Upgrade and verification rules

Run `bin/restora doctor -n backups --policy payments` for each policy. Look for `ChecksChanged` in `verificationReasons`. Existing records without a rules digest remain in history and require a new verification before automatic recovery. Keep your retention safeguards enabled during migration.

```sh
bin/restora verify -n backups --policy payments --wait --progress
bin/restora gate -n backups --policy payments,shop-mysql --output json
bin/restora restore -n backups --policy payments --plan
```

The operator freezes a versioned digest of the policy source, storage configuration, runner profile name and policy checks when it creates a verification plan. Extra manual assertions cannot replace required checks. Check order, omitted default Error severity, scheduling and objectives do not change this digest. A new SQL expression, threshold or source does. The digest includes the UID and generation of a referenced BackupStorage. Replacing it or editing its spec invalidates previous results. Changes inside a Secret or image mapping require an explicit recheck. Kubernetes jobs with checks must return the matching executed-check digest. Upgrade custom images together with the operator. Use a new profile name for a changed image.

A failed recheck supersedes an earlier pass for the same copy. If another copy still qualifies, a managed restore plan can show it even when the latest attempt failed. A historical pass can still protect a copy from retention. Review the plan before recovery. The gate does not enforce objectives on a restore request.

## Policy goals

Merge the following into the [managed example](managed.yaml). Choose limits that include scheduling delays and expected runtime.

```yaml
spec:
  verification:
    enabled: true
    objectives:
      maxBackupAge: 30h
      maxVerificationAge: 26h
      maxRestoreDuration: 20m
      maxVerificationDuration: 45m
    anomalies:
      enabled: true
```

With `skipAlreadyVerified`, a scheduled verification still runs when the evidence would expire before the next slot. The four clocks measure time since managed backup start, time since verification completion, the restore step, and elapsed verification time. An external S3 object's LastModified measures upload age. Use `spec.source.existingBackups.maxAge` for this. Setting `maxBackupAge` on a dump without a known snapshot time yields `UnknownSnapshotTime`. Verification time in a sandbox is only an estimate for recovery planning.

The read-only gate reads Kubernetes metadata in one namespace. It lists Verifications, reads each named BackupPolicy and referenced BackupStorage, and checks managed backup availability through the restore planner. Grant get on Backups for pending manual checks and list on Backups for managed selection. A referenced storage requires a successful probe for the current generation. It never downloads the object. JSON version 1 includes one verdict per requested policy, the last attempt, selected URI and version when available, measured ages, reasons and warnings. Any pending verification, failed latest attempt, missing evidence, stale status, missed objective or missing policy blocks a pass. Exit codes are 0 for all passing, 1 for a failed gate or request, 2 for invalid arguments or configuration and 4 for a timeout. Recheck immediately before a deployment. A pass cannot guarantee continued object availability.

## History and warnings

```sh
bin/restora history -n backups --policy payments --since 30d --limit 20
bin/restora history -n backups --policy payments --format html > history.html
bin/restora history --input ./receipts --format json > history.json
```

The default limit is 20 and the maximum is 10000. History includes retained records only. A successful entry may refer to old rules. The offline command reads regular `*.json` files directly inside the directory, each up to 8 MiB. Use completed verification receipts or exported reports with timestamps. Keep output files outside the input directory. Invalid reports fail the command. Local history has no live policy for comparison. Each file counts as one observation. Keep reports private because paths and check results may be sensitive.

Opt-in anomaly warnings compare each successful observation with the median of up to 14 previous distinct copies, with at least five samples per measure. Comparisons require the same policy UID, rules, format and scope. Rechecks of the same URI and version count once. Unversioned overwrites at a fixed key cannot build a baseline. The thresholds are size below 70% or above 200% (excluding xbcloud), table count below 90%, or restore duration above 200%. Missing measurements are ignored. Warnings alone never block the gate or delete a copy.

## Standalone recovery

Use matching runner and CLI builds to record executed checks. The default PostgreSQL image tag matches the CLI version. Before publication, run `make build images PG=17` and supply `--runner-image restora-runner:17-dev` on verification. Adjust the major to match your dump. For managed archives use the same YAML check list for verification and selection.

```sh
bin/restora restore --plan --from s3://example/payments/ --latest-verified --checks checks.yaml
```

Repeat `--checks` when executing. Older records without the matching executed-check digest are excluded. Without this flag the CLI uses the recorded result alone and the preview shows `checksCompared: false`. Use `--progress` on standalone verify or restore for streamed download bytes on stderr. A permanent PostgreSQL restore also shows bytes sent to pg_restore. Transfer completion does not mean the database has finished restoring. Kubernetes commands with `--wait` or `--wait-verified` show stage changes.

### If the original cluster is gone

Keep the S3 location, region, account access, expected check file, policy UID and deployment configuration outside the cluster. From a trusted recovery host with the CLI and matching PostgreSQL tools, provision an empty database on a replacement server or in another cluster. Supply its connection URL through the TARGET_DB environment variable. Check that the selected dump contains the required data, including any exclusions.

```sh
bin/restora list --from "$PREFIX" --region "$REGION"
bin/restora restore --plan --from "$PREFIX" --region "$REGION" \
  --policy-uid "$POLICY_UID" --latest-verified --checks checks.yaml
bin/restora restore --from "$PREFIX" --region "$REGION" \
  --policy-uid "$POLICY_UID" --latest-verified --checks checks.yaml \
  --target-url-env TARGET_DB --progress
```

This procedure uses the managed PostgreSQL catalog in S3. Selection runs again at execution. If strict selection finds no match, inspect the manifest and verify the intended copy with matching checks before retrying. Standalone verification of a managed manifest requires write access for its receipt. A local HTML report cannot authorize recovery. Validate the recovered data and set up roles, grants and application connections before switching traffic.

## Extensions

An administrator can approve PostgreSQL verification images in Helm values. Build from the matching Restora runner, install the extension for that major, retain the runner entrypoint and UID/GID 999, and pin the trusted image by digest. The image runs with the job's permissions. Review it before approval.

```yaml
runners:
  profiles:
    geo-v1:
      "17": registry.example.org/restora-geo:17
```

Set `spec.verification.runnerProfile: geo-v1` on the policy. Missing mappings fail with `RunnerProfileUnavailable`. Admission rejects Percona policies with a PostgreSQL profile. The profile affects verification only. Provision extensions separately on a permanent recovery target.

## Fresh S3 upload with stale rows

For a PostgreSQL dump containing a regularly updated orders table, append this entry to `spec.verification.checks` in the [external policy](existing-postgres.yaml). In standalone mode save the list as a checks file for `verify --checks`.

```yaml
- name: latest-order
  dataFreshness:
    table: public.orders
    column: created_at
    relativeTo: VerificationTime
    maxAge: 24h
```

Choose the threshold for the real event schedule, including quiet periods and the delay before verification. Use a timestamp with time zone or UTC values. Restora reports the latest timestamp and acceptable interval. Old or missing values fail with `DataTooOld`. Values after verification started fail with `DataInFuture`. Review clock synchronization if this happens. A recently uploaded object can fail either check. This measurement alone cannot establish the amount of data lost during an incident.

The [standalone integration test](../test/standalone/run.sh) exercises recent, stale and future rows, a missing extension and a missing RLS role against temporary PostgreSQL and S3-compatible services. The last two cases fail during restore. Check the target environment before replacing the backup.

## Optional application checks

Adapt these PostgreSQL checks to your schema and expected activity. For MySQL logical dumps replace `public.` with `restora.` and use the MySQL time expression below. For physical backups use the actual database name. Use indexed keys and timestamps. Grouping and anti-joins can scan large tables even when the result is a single integer.

```yaml
- name: unique-order-reference
  sql:
    query: SELECT COUNT(*) FROM (SELECT reference FROM public.orders GROUP BY reference HAVING COUNT(*) > 1) AS duplicates
    expect: {eq: 0}
- name: linked-orders
  sql:
    query: SELECT COUNT(*) FROM public.orders o LEFT JOIN public.customers c ON c.id=o.customer_id WHERE c.id IS NULL
    expect: {eq: 0}
- name: expected-environment
  sql:
    query: SELECT COUNT(*) FROM public.environment WHERE name='production'
    expect: {eq: 1}
- name: recent-order
  sql:
    query: SELECT COUNT(*) FROM public.orders WHERE created_at >= CURRENT_TIMESTAMP - INTERVAL '36 hours'
    expect: {gt: 0}
```

For MySQL use `SELECT COUNT(*) FROM restora.orders WHERE created_at >= CURRENT_TIMESTAMP - INTERVAL 36 HOUR`. Time-based SQL here uses the verification clock. An old historical snapshot can legitimately fail this check.
