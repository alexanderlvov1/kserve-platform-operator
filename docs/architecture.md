# Architecture

The operator manages one cluster-scoped `KServePlatform` resource (singleton name `default`).
It wraps the pinned upstream KServe Helm charts (`kserve-crd`, `kserve-resources`,
`kserve-runtime-configs`, embedded under `internal/helm/charts/<version>/`); it does not reimplement them. See
`docs/adr/0001-operator-wraps-helm-sdk.md` for the decision.

## Reconcile order

finalizer -> prerequisite checks (read-only) -> `kserve-crd` (forward-only) -> `kserve-resources`
-> drift probe -> readiness poll -> `kserve-runtime-configs` (installed once the KServe workloads
are Ready, with `kserve.servingruntime.enabled=true`, so the ClusterServingRuntimes exist) ->
namespace bootstrap -> orphan detection -> observability objects -> status patch.

- Helm calls are non-blocking: the operator sets `Progressing=True`, issues the call and polls on
  requeue (15s).
- `kserve-crd` is never rolled back (Helm rollback does not cover CRDs). A failed
  `kserve-resources` or `kserve-runtime-configs` upgrade is rolled back to an explicit earlier
  revision (after a readiness timeout of a values-only change, the newest earlier revision whose
  appVersion or values differ), recorded in `status.lastFailedUpgrade`, and not retried until the
  generation changes or the backoff (1m, doubling, cap 1h) expires. A failed `kserve-crd` upgrade is
  retried the same way, through `Upgrade`, never rolled back. A failed same-version drift repair is
  retried after one minute.
- Drift repair covers missing objects and lost managed labels, not edits to fields.
- Team namespaces from `spec.namespaces[]` get a ResourceQuota, LimitRange, NetworkPolicy and a
  RoleBinding to `kserve-platform-team-edit`. Namespaces are never deleted; removed entries show up
  in `status.orphanedNamespaces`. The operator and KServe namespaces, and an existing Namespace
  without the `platform.kserveplatform.io/bootstrapped-by` label, are not touched; they are
  reported through `Degraded=True`, reason `NamespaceRejected`, and an Event. The CRD rejects `kube-*`
  and `default`.
- With `observability.enabled` (and the Prometheus Operator CRDs present) the operator server-side
  applies a `ServiceMonitor` (`kserve-platform-controller-metrics`) and a Grafana dashboard ConfigMap
  (`kserve-platform-dashboard`, label `grafana_dashboard: "1"`) in the KServe namespace, and deletes
  only those two labelled objects when it is disabled. The ServiceMonitor selects
  `kserve-controller-manager-metrics-service` of the `kserve-resources` chart (port `https`, 8443,
  kube-rbac-proxy) using the Prometheus service account token and `insecureSkipVerify`, because the
  proxy's certificate is self-signed. The Prometheus service account needs RBAC for the metrics
  endpoint; the operator does not grant it.
- Deleting the CR is blocked (`UninstallBlocked`) while InferenceServices exist, unless annotation
  `platform.kserveplatform.io/allow-orphan-isvcs: "true"` is set. CRDs are kept unless
  `platform.kserveplatform.io/delete-crds` equals the object's `metadata.uid`; any other value is
  ignored with a Warning Event. Uninstall order: `kserve-runtime-configs`, `kserve-resources`, then
  (with delete-crds) `kserve-crd`.

## Operator chart (`charts/kserve-platform-operator`)

Carries the CRD (`templates/crd.yaml`, annotated `helm.sh/resource-policy: keep`), Deployment,
ServiceAccount, ClusterRole/ClusterRoleBinding, a leader-election Role/RoleBinding and the
`kserve-platform-team-edit` ClusterRole. Helm release state of the KServe charts is stored as
Secrets in the operator namespace.

Regenerate generated chart files:

- `make chart-crds` copies `config/crd/bases/*.yaml` into the chart and adds the keep annotation.
- `bash hack/gen-chart-rbac.sh` regenerates `templates/clusterrole.yaml`
  (`--check` fails when stale).
- `make verify-chart-crds` and `make helm-lint` check the chart.

`image.tag` is empty by default (falls back to `appVersion`); there is no digest pin until a
release is published.
