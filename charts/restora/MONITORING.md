# Monitoring and notifications

The community operator exposes Prometheus metrics on the internal `<release>-restora-metrics` Service at `/metrics` on port 8080. Keep it internal and limit access to the monitoring stack. No database rows, SQL text, storage keys or credentials are metric labels.

## Enable collection

Install Prometheus Operator with a Prometheus instance first. For an existing Helm release, use its current chart and values together with the settings below. Adjust the release and namespace names to match your installation.

```sh
helm upgrade restora charts/restora -n backups --reuse-values \
  --set monitoring.enabled=true \
  --set monitoring.labels.release=kube-prometheus-stack \
  --set monitoring.dashboard.enabled=true
```

This creates a ServiceMonitor, PrometheusRule and dashboard ConfigMap. The chart does not install Prometheus, Alertmanager or Grafana. The default installation requires none of their CRDs. Set `monitoring.rules.enabled=false` for collection alone. To enable everything, adapt [monitoring-values.yaml](monitoring-values.yaml) and pass it with `-f` instead of the individual overrides.

Prometheus must select the release namespace and labels via its ServiceMonitor and rule selectors. Alertmanager needs matching AlertmanagerConfig selectors and namespace selectors. The example label `release: kube-prometheus-stack` must match the installed stack. Check the [Prometheus Operator alerting guide](https://prometheus-operator.dev/docs/developer/alerting/) for selector configuration.

The ServiceMonitor sets `restora_instance` to `<release namespace>/<release name>`. With target labels taking precedence, the original policy namespace becomes `exported_namespace`, which is also copied to `policy_namespace`. The alert's `namespace` remains the Helm release namespace for Alertmanager routing. Thus an operator watching several namespaces can send notifications through its own AlertmanagerConfig. Restrict access to that receiver accordingly.

## Dashboard

Use the Grafana sidecar to discover ConfigMaps labelled `grafana_dashboard: "1"` in the release namespace or import [restora.json](dashboards/restora.json) manually. Select your Prometheus data source, operator, namespace and policy. One dashboard covers all selected releases. Provision it once per Grafana instance to avoid duplicate dashboard UIDs. The Prometheus retention period determines how far back panels can query.

The overview shows readiness, eligible verified backups and suspended policies. The remaining panels show snapshot age, restore duration, time since a successful verification, external upload age, backup size, policy problems, operation outcomes and p95 verification time. A missing measurement produces a gap. A previous good copy can remain available while the latest verification fails.

## Alerts and recovery objectives

| Alert | Meaning |
| --- | --- |
| RestoraOperatorDown | No scrape target is up for this operator. |
| RestoraBackupFailed | The latest completed backup failed. |
| RestoraVerificationFailed | The latest verification failed or a previously verified artifact no longer matches. |
| RestoraStorageUnavailable | The policy references missing or unavailable storage. |
| RestoraExternalBackupStale | The selected external upload exceeds the policy's `maxAge`. |
| RestoraRetentionFailed | The policy reports a retention failure. |
| RestoraCheckWarnings | Verification reported warnings or an enabled anomaly rule fired. |
| RestoraObjectiveMissed | A [policy objective](../../examples/readiness.md) exceeded its limit or lacks the required evidence. Inspect the ObjectivesMet condition and run `restora gate`. |
| RestoraNoVerifiedBackup | Verification is enabled but no eligible verified copy has been available for `missingAfter`. |
| RestoraRPOExceeded | The newest verified managed snapshot is older than `rpoSeconds`. |
| RestoraRTOExceeded | The test restore stage for the current verified copy exceeded `rtoSeconds`. |

Alerts use a five-minute hold by default, except for `RestoraNoVerifiedBackup` which waits 26 hours. Allow enough time for your first scheduled verification. Suspended policies suppress policy alerts and remain visible in Grafana. Alertmanager can report a resolution when a policy is suspended or removed. Check the latest Verification before treating a resolution as evidence of recovery.

RPO and RTO thresholds are release-wide and disabled at zero. The example uses 24 hours and 15 minutes. RPO uses the backup start time of a verified managed snapshot. External uploads only supply S3 LastModified, which can differ from snapshot time. With xbcloud it describes the inventory. RTO measures a test restore and excludes queueing, S3 transfer, checks and application cutover. It is an indicator for recovery drills, not a production recovery guarantee.

## Send notifications

Use an existing Alertmanager route or enable the chart's AlertmanagerConfig. Each configured receiver gets firing and resolved notifications grouped by alert, operator and policy. Delete unused receiver blocks from your values file. Keep credentials and webhook URLs in Secrets in the Helm release namespace, accessible to Prometheus Operator. Provision them through your secret manager.

| Receiver | Example Secret | Key | Additional setting |
| --- | --- | --- | --- |
| Slack incoming webhook | restora-slack | url | Optional channel allowed by the webhook |
| Telegram bot | restora-telegram | token | Numeric chat ID, quoted for large or negative IDs |
| Generic webhook | restora-webhook | url | Endpoint accepting Alertmanager webhook POSTs |

The Restora operator does not read these Secrets. Alertmanager handles delivery, grouping, retries and silences. With `notifications.enabled=false`, existing global Alertmanager routes may still deliver alerts from the installed rules.

## Check the installation

```sh
kubectl -n backups get servicemonitor,prometheusrule,alertmanagerconfig
kubectl -n backups port-forward service/restora-restora-metrics 8080:8080
# In another terminal
curl -fsS http://localhost:8080/metrics | grep '^restora_'
```

Check Prometheus targets, then query `restora_policy_ready` and `restora_policy_problem == 1`. Metrics appear after a policy has reconciled. Use a disposable policy and local test receiver for delivery tests. Run `make test-monitoring` to evaluate the rendered rules with promtool and synthetic time series.
