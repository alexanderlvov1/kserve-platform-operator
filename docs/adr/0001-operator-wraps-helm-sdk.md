# ADR 0001: Operator wraps the Helm v4 Go SDK

Status: accepted (pending plan approval). Date: 2026-12-29.
Plan: `.omc/plans/ralplan-kserveplatform-crd.md`. Spec: `.omc/specs/deep-interview-kserveplatform-crd.md`.

## Decision

A Go/kubebuilder operator with a cluster-scoped singleton `KServePlatform` installs the pinned upstream
KServe charts (`kserve-crd` and `kserve-resources`, v0.21.0) with the Helm v4 Go SDK
(`helm.sh/helm/v4`, verified at v4.3.3). `kserve-resources` gets install/upgrade/rollback through Helm
release history. `kserve-crd` is forward-only. Drift repair is an existence probe over the release
manifest. Helm calls are non-blocking and progress is polled via `Progressing`.

Alternatives (render + server-side apply with inventory; raw manifests; Flux `HelmRelease`; runtime
OCI pull) are recorded in the plan's RALPLAN-DR section and are not repeated here.

## Pinned charts

`hack/fetch-charts.sh` pulls both charts into `internal/helm/charts/v0.21.0/` and verifies
`internal/helm/charts/SHA256SUMS` (sha256 of the `.tgz` files). Run twice: the pull is reproducible
(second run printed `OK` for both). The OCI manifest digests from the plan were reproduced:
`kserve-crd` `sha256:c8cebeaa...37bf1`, `kserve-resources` `sha256:2d189c8c...f1e9a`.
Note that SHA256SUMS holds file hashes, which differ from the OCI manifest digests.

## Helm v4 SDK verification (against module source `helm.sh/helm/v4@v4.3.3`, `pkg/`)

| Item | Finding | M2 must use |
|---|---|---|
| Wait API | `Wait bool` is gone. Field is `WaitStrategy kube.WaitStrategy` on `action.Install`, `Upgrade`, `Rollback`, `Uninstall`, plus `WaitOptions []kube.WaitOption`, `WaitForJobs bool`, `Timeout time.Duration`. Values: `kube.StatusWatcherStrategy` ("watcher"), `kube.LegacyStrategy` ("legacy"), `kube.HookOnlyStrategy` ("hookOnly"). An **empty** strategy is an error: `GetWaiterWithOptions` returns "wait strategy not set". | Non-blocking calls must set `WaitStrategy = kube.HookOnlyStrategy` (waits only for hook Pods/Jobs, not chart resources). Never leave it empty. Do not set `RollbackOnFailure` with HookOnly: Helm silently upgrades it to `StatusWatcherStrategy` (`upgrade.go` L187, `install.go` L359). |
| Rollback options | `action.Rollback{Version int, Timeout, WaitStrategy, WaitOptions, WaitForJobs, DisableHooks, ForceReplace, ForceConflicts, ServerSideApply string, CleanupOnFail, MaxHistory int}`. `Run(name) error`. `Version == 0` means "previous revision" (current-1), which may be a failed revision; set `Version` explicitly to the last `deployed` revision. There is no `RollbackOnFailure` on Rollback. | `Rollback.Version = <last deployed revision>` |
| Server-side apply default | `NewInstall` sets `ServerSideApply: true`. `NewUpgrade` and `NewRollback` set `ServerSideApply: "auto"` (a **string**: "true"/"false"/"auto"); "auto" follows the previous release's `ApplyMethod` ("ssa"/"csa"). `ForceConflicts bool` exists. | Install `ServerSideApply=true`; Upgrade/Rollback keep "auto" or set "true" explicitly. |
| Unchanged-values `Upgrade` recreates deleted objects | Yes, by code reading: `kube.Client.update` (`pkg/kube/client.go` L575-607) does a GET per **target** resource and creates it on NotFound, independent of the previous release manifest. I found no "no changes" short-circuit in `upgrade.go`, so an Upgrade with unchanged values always writes a new revision. Verified at runtime on kind (see checklist below). | Drift repair via `Upgrade` works and always adds a revision, so only upgrade when the probe finds drift. The SSA-of-missing-objects fallback is not needed. |
| Release status / `pending-*` | `release/common.StatusDeployed` ("deployed"), `StatusPendingInstall`, `StatusPendingUpgrade`, `StatusPendingRollback` ("pending-install"/"pending-upgrade"/"pending-rollback"), plus failed/superseded/uninstalled. `action.Status.Run(name)` and `action.History.Run(name)` return `release.Releaser` (an `any`); read them through `release.NewAccessor(rel)` -> `Accessor{Name, Namespace, Version, Manifest, Status() string, Chart() chart.Charter, ApplyMethod, DeployedAt, Labels, Hooks, Notes}`. | Use the accessor API above and compare `Status()` strings. |
| Chart metadata / appVersion | `Accessor.Chart()` returns `chart.Charter` (`any`). `chart.NewAccessor(ch)` exposes `Name()` and `MetadataAsMap()`; the concrete v2 chart is `helm.sh/helm/v4/pkg/chart/v2.Chart` with `Metadata.AppVersion`. Charts load with `pkg/chart/loader.LoadArchive(io.Reader)` (returns `chart.Charter`) | `installedVersion` = AppVersion of the latest revision whose `Status()=="deployed"`. |
| Install/Upgrade signatures | `Install.Run(ch chart.Charter, vals map[string]any) (release.Releaser, error)` and `RunWithContext(ctx, ...)`; `Upgrade.Run(name, ch, vals)` / `RunWithContext`; `Uninstall.Run(name) (*release.UninstallReleaseResponse, error)`. Upgrade has `MaxHistory int`, `PostRenderer`, `PostRenderStrategy`, `CleanupOnFail`, `RollbackOnFailure`, `ReuseValues`, `ResetValues`. `Install` has `ReleaseName`, `Namespace`, `CreateNamespace`, `SkipCRDs`, `PostRenderer`. | Use `RunWithContext` with a cancelable ctx. |
| Storage / init | `action.Configuration.Init(getter genericclioptions.RESTClientGetter, namespace, helmDriver string)`; `helmDriver="secret"` for Secret storage. `cfg.Releases.MaxHistory` is set from `Upgrade.MaxHistory` / `Rollback.MaxHistory`. | `MaxHistory=10`. |
| Post-renderer interface | `postrenderer.PostRenderer` is `interface { Run(renderedManifests *bytes.Buffer) (modifiedManifests *bytes.Buffer, err error) }` (`pkg/postrenderer`). Any Go type implementing it can be assigned to `Install/Upgrade.PostRenderer`; `PostRenderStrategy` defaults to `PostRenderStrategyCombined` (hooks and templates in one buffer). `NewPostRendererPlugin` is plugin-only and not needed. | Implement `Run` in `internal/helm/postrender.go`. |
| Helm v3 end of support | Helm blog "Helm 4 Released" (2025-11-17): v3 bug fixes until **2026-07-08**, security fixes until **2026-11-11**. Both dates are already past (today 2026-12-29), which confirms v4 as the SDK choice. | none |
| v4 blockers | None found. The SDK covers every plan need. | |

## Manual-on-kind checklist (plan M0): run on kind v0.33.0, `kindest/node:v1.34.0`, 2026-12-30

Run through the operator (real Helm v4 client) via `make test-e2e` plus manual probes on the same cluster.
The charts were installed by the operator, not by `helm install`, so the "both charts" item is verified
through the SDK path rather than the Helm CLI.

- [PASS] `kserve-crd` and `kserve-resources` v0.21.0 installed by the operator with the `local` profile;
  `KServePlatform` reached `Ready=True` in about 40 s; `kserve-controller-manager` 2/2 Available.
- [PASS] No Ingress created in the local profile (`kubectl get ingress -A` empty). HTTPRoute was not
  checked separately (Gateway API CRDs are not installed on this cluster).
- [PASS] sklearn-iris (RawDeployment, CPU) became Ready and `POST /v1/models/sklearn-iris:predict`
  with `{"instances":[[6.8,2.8,4.8,1.4],[6.0,3.4,4.5,1.6]]}` returned `{"predictions":[1,1]}`.
- [PASS] Uninstall: deleting the CR with an InferenceService present gave `Ready=False/UninstallBlocked`
  and kept the finalizer. After deleting the InferenceService the CR disappeared, release
  `kserve-resources` was uninstalled, `kserve-crd` and the KServe CRDs were kept, namespaces `team-a` and
  `kserve` were kept (by design, see plan).
- [VERIFIED] "Unchanged-values `Upgrade` recreates deleted objects": after deleting ConfigMap
  `inferenceservice-config`, Service `kserve-webhook-server-service` and Deployment
  `kserve-controller-manager`, the drift probe fired and one Helm v4 `Upgrade` recreated all three and
  added revision 2 (`superseded` 1, `deployed` 2). The source reading is confirmed. Deleting only the
  Service/ConfigMap is repaired only on the next steady-state resync (10 min), because the controller
  watches Deployments but not Services/ConfigMaps.
- [FINDING] The pinned charts do not install any `ClusterServingRuntime`. KServe v0.21.0 ships them in a
  third chart, `kserve-runtime-configs` (value `kserve.servingruntime.enabled=true`, disabled by
  default). Without it an InferenceService stays `Unknown` with `NoSupportingRuntime`. Decision: the operator
  installs it as a third release, `kserve-runtime-configs`, after `kserve-resources` is Ready.

## Consequences

Effectively cluster-admin RBAC; one operator release per KServe patch; drift covers missing objects and
labels, not field edits; Helm release Secrets in the operator namespace are state to back up.
