# Troubleshooting

Start with `kubectl get kserveplatform default -o yaml` and the operator logs
(`kubectl -n kserve-platform-system logs deploy/kserve-platform-operator`).

| Symptom | Likely cause / action |
|---|---|
| `PrerequisitesSatisfied=False`, reason `PrerequisitesMissing` | A prerequisite (cert-manager; Knative/Istio for Serverless; ServiceMonitor CRD for observability) is absent. See `status.prerequisites[]`. The operator installs nothing until they exist. |
| `Degraded=True`, `UpgradeFailed` | `kserve-resources` was rolled back. See `status.lastFailedUpgrade` and `helm -n <ns> history kserve-resources`. Fix the cause, then change the generation to retry. |
| `InstallFailed` | Failed first install was uninstalled and is retried with backoff. |
| `RecoveredPendingRelease` | A `pending-*` Helm release exceeded its timeout and was rolled back or uninstalled. |
| `DriftRepairFailed` | A managed object was missing and the repair upgrade failed. No rollback is attempted; retried next reconcile. |
| `DowngradeRejected` | Requested version is older than the installed one. Not supported. |
| `UninstallBlocked` | InferenceServices exist. See operations.md. |
| Forbidden errors in operator logs | The generated ClusterRole is missing a permission (derived statically, not verified at runtime). Re-run `hack/gen-chart-rbac.sh` after adding it to the extras list. |
| Namespace removed from spec still exists | By design; see `status.orphanedNamespaces`. |
| `helm template`/lint shows icon warning | Informational only. |
