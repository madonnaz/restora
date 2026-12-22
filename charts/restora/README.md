# Restora chart

Generate the CRDs from the repository root before packaging. Helm installs the definitions in `crds/` on first install. Upgrade the CRDs separately before upgrading the chart.

`watch.mode=Single` (default) grants access to the release namespace. Use `watch.mode=Namespaces` with an explicit nonempty `watch.namespaces` list for more namespaces. The leader lease remains in the release namespace. In `Cluster` mode only the release namespace gets the runner ServiceAccount automatically. Provision the same unprivileged ServiceAccount name with token automount disabled in each other namespace where Jobs will run.

Only trusted users should create Restora resources. An empty security allowlist allows all values for that setting. Configure allowed Secrets, endpoints and roles and restrict destinations via admission and network policy before using shared environments. No RBAC permissions are granted to the runner ServiceAccount by this chart. The operator creates Jobs that can mount permitted Secrets, so protect both the operator and its inputs. Pod-level network policies alone cannot distinguish the download init container from the restore process.

See [Monitoring and notifications](MONITORING.md) to enable Prometheus Operator, Grafana and Alertmanager integrations.
