# Architecture

The operator manages one cluster-scoped `KServePlatform` resource (singleton name `default`).
It wraps the pinned upstream KServe Helm charts (`kserve-crd`, `kserve-resources`, embedded
under `internal/helm/charts/<version>/`); it does not reimplement them. See
`docs/adr/0001-operator-wraps-helm-sdk.md` for the decision.

## Reconcile order

finalizer -> prerequisite checks (read-only) -> `kserve-crd` (forward-only) -> `kserve-resources`
-> readiness poll -> drift probe -> namespace bootstrap -> orphan detection -> status patch.

- Helm calls are non-blocking: the operator sets `Progressing=True`, issues the call and polls on
  requeue (15s).
- `kserve-crd` is never rolled back (Helm rollback does not cover CRDs). A failed
  `kserve-resources` upgrade is rolled back to the last `deployed` revision, recorded in
  `status.lastFailedUpgrade`, and not retried until the generation changes or backoff expires.
- Drift repair covers missing objects and lost managed labels, not edits to fields.
- Team namespaces from `spec.namespaces[]` get a ResourceQuota, LimitRange, NetworkPolicy and a
  RoleBinding to `kserve-platform-team-edit`. Namespaces are never deleted; removed entries show up
  in `status.orphanedNamespaces`.
- Deleting the CR is blocked (`UninstallBlocked`) while InferenceServices exist, unless annotation
  `platform.kserveplatform.io/allow-orphan-isvcs: "true"` is set. CRDs are kept unless
  `platform.kserveplatform.io/delete-crds: "true"` is set.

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
