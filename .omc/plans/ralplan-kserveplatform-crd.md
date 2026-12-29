# RALPLAN: KServePlatform CRD and Operator

**Status:** pending approval
**Mode:** SHORT (consensus, direct, no interview)
**Iteration:** 2 (revised after Architect CONCERNS + Critic ITERATE)
**Source spec:** `.omc/specs/deep-interview-kserveplatform-crd.md` (ambiguity 16%, PASSED)
**Repo state:** greenfield (README.md, LICENSE, skills-lock.json only)

---

## Requirements Summary

Build a Go/kubebuilder operator, shipped as a Helm chart, that manages a KServe serving platform through one cluster-scoped `KServePlatform` resource. The controller installs pinned upstream KServe Helm charts (no reimplementation). On top of that it adds what Helm alone does not do: status conditions, prerequisite reporting, drift repair, and ordered upgrade with automatic rollback. Team namespaces are bootstrapped from `spec.namespaces[]` and are never deleted. It must work on kind without a GPU, and CPU tests must not claim to prove GPU/CUDA behaviour.

Spec fields: `version`, `profile` (`local`|`enterprise`), `deploymentMode` (`RawDeployment`|`Serverless`), `gpu.enabled`, `observability.enabled`, `namespaces[]`.
Status: see "Status design" below.

### Verified facts (checked 2026-12-29 with helm v4.3.3 against `ghcr.io/kserve/charts`)

| Fact | Evidence |
|---|---|
| `oci://ghcr.io/kserve/charts/kserve-resources:v0.21.0` exists (appVersion v0.21.0). | `helm pull` succeeded, digest `sha256:2d189c8c9d51e1ad658f9a973eaf9ea73b251305e7f93507adb1b559303f1e9a`. |
| `oci://ghcr.io/kserve/charts/kserve-crd:v0.21.0` exists and ships the 6 `serving.kserve.io` CRDs under `templates/` (not `crds/`). | `helm pull` succeeded, digest `sha256:c8cebeaa0ecda5afa63c2a7e11de8f1e0f9ff7665eec1930b086e94850937bf1`; `templates/serving.kserve.io_*.yaml`. |
| `oci://ghcr.io/kserve/charts/kserve:v0.21.0` does **not** exist. | `FetchReference ... not found`. (The `kserve` chart exists at v0.15.2, which is stale.) |
| No `v0.21.1` and no `v0.22.0` of `kserve-resources` were published at check time; `v0.20.0` and `v0.21.0-rc1` exist. | `helm show chart` probes. |
| In `kserve-resources` v0.21.0 the values key is `kserve.controller.deploymentMode`, default `Knative`; the supported values are `Standard` and `Knative` (chart configmap comment). | `values.yaml` L109; `files/common/configmap.yaml` L566-569. |
| In `kserve` v0.15.2 the same key defaults to `"Serverless"` (older vocabulary). | `values.yaml` L89. |
| `kserve.controller.gateway.disableIngressCreation` exists (default `false`). | `values.yaml` L154. |

### Proposed defaults for the spec's open assumptions

| Open assumption (spec L86-89) | Proposed concrete default |
|---|---|
| KServe version to pin | **v0.21.0** (latest stable at check time). Charts: `kserve-crd` and `kserve-resources`. Recorded once in `hack/versions.env` (`KSERVE_VERSION=v0.21.0`) and in `internal/helm/versions.go` (`SupportedVersions`). Because no second v0.21 patch exists yet, the CRD `spec.version` enum is `[v0.21.0]` in v1. The upgrade/rollback path is proven in envtest by injecting a test-only version list into the fake (AC 3); a real patch-to-patch e2e upgrade is a follow-up for when v0.21.1 ships. |
| deploymentMode translation | Per supported version, in one table in `internal/helm/versions.go`: for `v0.21.x`: `RawDeployment -> kserve.controller.deploymentMode: Standard`, `Serverless -> Knative`. (For reference only, not supported: `v0.15.x` used `RawDeployment`/`Serverless` literally.) A table test asserts every SupportedVersion has a mapping for both modes. |
| Helm SDK major | `helm.sh/helm/v4` (the local CLI is already v4.3.3). Fallback to v3 only if M0 finds a v4 SDK blocker. **M0 verification item:** the claimed Helm v3 end-of-security-support date (Nov 2026) is not verified here; record the confirmed date or drop the claim. |
| Kubernetes / tooling | kind with a `kindest/node` image supported by KServe v0.21 (exact tag chosen in M0 from KServe's compatibility notes), kubebuilder v4.x, Go version from the kubebuilder scaffold, envtest assets matching the node minor. Pinned in `hack/versions.env`. |
| `local` vs `enterprise` profile | Layered values files embedded in the binary (`internal/helm/profiles/{local,enterprise}.yaml`), not separate code paths (README L159). **local**: KServe controller 1 replica, small requests, `kserve.controller.gateway.disableIngressCreation: true` (no ingress controller on kind; smoke test uses port-forward; M0 confirms no Ingress/HTTPRoute is created), PodSecurity label `baseline`, quota per namespace cpu=4 / memory=8Gi / `requests.nvidia.com/gpu`=1 only when gpu.enabled, NetworkPolicy allows same-namespace plus the kserve namespace. **enterprise**: KServe controller 2 replicas where the chart supports it, larger requests, **Gateway API CRDs required** as a prerequisite, PodSecurity `restricted`, quota cpu=32 / memory=128Gi / gpu=4 when gpu.enabled, NetworkPolicy default-deny ingress except from the kserve and gateway namespaces. Each per-namespace quota can be overridden in `namespaces[].quota`. |
| Serverless / Knative prerequisites | `deploymentMode: Serverless` adds required prerequisite checks: the Knative Serving CRD (`services.serving.knative.dev`) and a networking layer (Istio `gateways.networking.istio.io` CRD **or** the Kourier Deployment in `kourier-system`). If either is missing: `Ready=False`, `PrerequisitesSatisfied=False`, reason `PrerequisitesMissing`. Nothing is installed. Serverless is documented as "Implemented, not tested locally" (README L309-315). |
| Prometheus Operator for observability | With `observability.enabled: true`, the `servicemonitors.monitoring.coreos.com` CRD becomes a required prerequisite. If missing: `Ready=False`, reason `PrerequisitesMissing`, and `ObservabilityReady=False`. The Grafana dashboard ships as a ConfigMap labelled `grafana_dashboard: "1"`. |
| cert-manager | Always required. Check: the `certificates.cert-manager.io` CRD exists and the `cert-manager-webhook` Deployment (namespace configurable, default `cert-manager`) has `Available=True`. |
| GPU | `gpu.enabled` adds an **informational** (non-blocking) check, `GPUCapacityAdvertised`: true if any node advertises `gpu.resourceName` (default `nvidia.com/gpu`, overridable). The message says this does not verify CUDA. |
| API group / singleton | Group `platform.kserveplatform.io`, version `v1alpha1`. Singleton enforced by CEL `self.metadata.name == 'default'`. |

### Status design

- `observedGeneration` (top level) set on every status patch.
- Fixed condition types, all always present: `Ready`, `PrerequisitesSatisfied`, `Progressing`, `Degraded`, `ObservabilityReady` (`True` with reason `Disabled` when observability is off). Each carries its own `observedGeneration`.
- Reasons used: `PrerequisitesMissing`, `Installing`, `Upgrading`, `RollingBack`, `UpgradeFailed`, `InstallFailed`, `DriftRepairFailed`, `ReleaseStuck`, `RecoveredPendingRelease`, `DowngradeRejected`, `UninstallBlocked`, `UninstallFailed`, `Reconciled`.
- `installedVersion`: derived from the chart `appVersion` of the latest `kserve-resources` Helm release revision in `deployed` state (never from a `pending-*` or `failed` revision, and not copied from spec).
- `lastFailedUpgrade {version, generation, time, attempts}`: set on `UpgradeFailed`. The controller does not retry the upgrade to that version until `metadata.generation` changes or an exponential backoff expires (base 1m, doubling, cap 1h). This stops requeues from looping Upgrade -> Rollback and exhausting the 10-revision history (`MaxHistory=10`). Cleared on a successful upgrade.
- `prerequisites[]`: `{name, required, satisfied, message}`.
- Drift is **not** a condition: each repair emits a `Normal` Event `DriftRepaired` and sets `status.lastDriftRepair {time, objects[]}`. A failed repair sets `Degraded=True`, reason `DriftRepairFailed`.
- `orphanedNamespaces[]`.

---

## Non-Goals

| Spec non-goal | How the plan enforces it |
|---|---|
| Model training pipelines | No training CRDs, controllers or charts. The only workload the repo ships is the e2e test fixture `sklearn-iris` InferenceService under `test/e2e/testdata/`. |
| Mandatory model registry | No registry field in the spec. The sample ISVC uses a public pinned `storageUri`. |
| Specific identity platform | RBAC uses only Kubernetes RoleBindings to a `kserve-platform-team-edit` ClusterRole; subjects come from the user. No OIDC/IdP integration. |
| Installing NVIDIA drivers | `gpu.enabled` only sets quota and an informational capacity check. No DaemonSets, no GPU operator chart. |
| Installing cert-manager or the networking layer | Prerequisite checks are read-only discovery/GETs. The ClusterRole has no create verb on cert-manager/Istio/Knative installation kinds beyond what the KServe chart itself renders (see RBAC). The e2e installs cert-manager as a **test fixture** in `hack/install-test-prereqs.sh`, never from the operator. AC 6 asserts zero Install calls when a prereq is missing. |
| Separate `TeamEnvironment` CRD | Only one Kind (`KServePlatform`) is scaffolded; teams live in `spec.namespaces[]`. AC 7 kind list check. |
| Multiple simultaneous KServe minors | `spec.version` enum generated from `SupportedVersions`, which holds one minor; a unit test fails if it holds more than one minor. |
| Verifying GPU function in tests | No GPU CI job. `docs/compatibility.md` and the GPU status message say "not verified". |

---

## RALPLAN-DR Summary

### Principles
1. **Wrap, don't reimplement.** Upstream KServe Helm charts are the install source of truth (spec L48).
2. **Value lives in lifecycle and status**, not in duplicating Helm values (spec L44, README L31-34).
3. **Non-destructive by default.** Never delete namespaces, workloads or InferenceService CRDs without an explicit opt-in, and never leave InferenceServices orphaned without their controller.
4. **Honest verification levels.** Separate Implemented / Tested locally / Tested on GPU cluster (README L305-315).
5. **Reproducible and pinned.** No `latest` (README L114-115: pin chart and image versions). Embedding the chart `.tgz` for offline install is a **plan decision**, not a README requirement; container images still come from a registry, so air-gapped installs also need an image mirror.

### Decision Drivers (top 3)
1. **Correct rollback and upgrade semantics** with minimal custom code (AC 3).
2. **Testability in envtest with a fake Helm client**, plus a real kind smoke test (AC 3-5, 8).
3. **Drift detection that does not bloat release history** or hammer the API server.

### Viable Options: install engine

**Option A: Helm Go SDK release management with a drift probe. CHOSEN (with synthesis, see ADR).**
- Pros: native `helm history`/`helm rollback` and `helm list -A` visibility. Rollback for `kserve-resources` needs no custom bookkeeping. Easy to put behind an interface for a fake.
- Cons: every `Upgrade` creates a revision, so drift repair only upgrades when the probe finds drift. `pending-*` lock states must be handled. Helm rollback does not cover CRDs, so `kserve-crd` is forward-only. Broad RBAC.
- M0 verification item: whether Helm v4 defaults to server-side apply and whether an `Upgrade` with unchanged values recreates objects missing from the cluster (Helm v3 three-way merge did). The drift-repair design depends on this.

**Option B: render with the Helm SDK (client-only) and server-side-apply with an inventory.**
- Pros: matches spec L48 wording "render and apply" literally; precise field-level drift via SSA ownership; no Helm pending-state locks; no revision growth; watch-driven repair.
- Cons: rollback, pruning, hooks and an inventory store must be hand-built, close to reimplementing Helm (Principle 1); no `helm list` visibility; more code for AC 3.
- Status: viable, not chosen for v1. SSA dry-run for field-level drift is a follow-up.

**Option C: raw/kustomized manifests from a KServe release. INVALIDATED.** Breaks spec L48/L78 ("do not reimplement"); every bump needs manual regeneration.

**Option D: delegate to Flux helm-controller (`HelmRelease`). REJECTED.**
- Pros: mature install/upgrade/rollback/drift-detection already built.
- Rejection rationale: (1) adds a runtime dependency on Flux that the spec does not list; (2) the operator would then have to either install Flux, which conflicts with "prerequisites are checked, not installed", or require it, which widens the prerequisite surface every user must satisfy; (3) the status surface (the CRD's whole justification, spec L44) becomes a projection of another controller's conditions and timing that we do not control; (4) the README's GitOps path already covers "Helm + GitOps" — an operator that only wraps Flux adds no lifecycle value over it (README L28-34).

### Viable Options: chart sourcing
- **A1, embed the chart `.tgz` with `go:embed` (CHOSEN):** offline, reproducible, works in envtest. Con: larger binary, new operator release per KServe patch.
- **A2, pull from OCI at runtime:** smaller binary; needs network/credentials, supply-chain risk without digest pinning. Follow-up: optional `spec.chartRepository`.

### Viable Options: repo structure
- **R1, kubebuilder layout at repo root (CHOSEN):** `api/`, `cmd/`, `internal/`, `config/`, `charts/kserve-platform-operator/`, `test/`, `hack/`, `docs/`. Single go.mod (README L98-100).
- **R2, operator in `operator/` with its own go.mod:** rejected for v1; `charts/kserve-platform/` stays reserved.

---

## Acceptance Criteria (testable)

All envtest specs carry a unique label in their description (`[AC1]`...`[AC6]`), run via `make test GINKGO_FOCUS='\[ACn\]'`. envtest runs no controllers other than ours, so any "Available" state (e.g. cert-manager-webhook) is faked by writing Deployment `.status` in fixtures.

1. **Cluster-scoped CRD with schema validation.** `yq '.spec.scope' config/crd/bases/platform.kserveplatform.io_kserveplatforms.yaml` prints `Cluster`. `[AC1]` passes: invalid `profile`, invalid `deploymentMode`, unsupported `version`, name != `default`, duplicate `namespaces[].name` (`+listType=map`, `+listMapKey=name`), and a `spec.version` downgrade (CEL transition rule over a generated version ordinal, not string comparison; the test includes a semver pair such as `v0.21.10` -> `v0.21.9` in an injected version list) are rejected; a valid object is accepted.
2. **Status surface.** `[AC2]` passes: after reconciling with prereqs met, all five condition types are present, `observedGeneration == metadata.generation`, `Ready=True`, `installedVersion` equals the fake release's chart appVersion, and `prerequisites[]` has one entry per check.
3. **Failed upgrade rolls back.** `[AC3]` passes, using a test-only `SupportedVersions` with two versions: the fake fails `Upgrade` of `kserve-resources`; assert `Ready=False`, `Degraded=True` reason `UpgradeFailed`, fake recorded `Rollback` of `kserve-resources` to the previous revision and **no** Rollback of `kserve-crd`, `installedVersion` still old, a `Warning` Event `RolledBack`. Sub-cases: failed first install (no revision) -> fake records `Uninstall` then a retried `Install` on next reconcile, reason `InstallFailed`; release in `pending-upgrade` past timeout -> rollback, reason `RecoveredPendingRelease`; `pending-install` past timeout -> uninstall-and-retry; after `UpgradeFailed`, further reconciles with unchanged `metadata.generation` before backoff expiry record **zero** additional `Upgrade`/`Rollback` calls, `status.lastFailedUpgrade` holds the failed version and generation, and a generation bump (or backoff expiry via an injected clock) allows exactly one new attempt.
4. **Drift repair.** `[AC4]` passes: (a) a Helm-managed fixture object is deleted and is recreated after the next reconcile, a `DriftRepaired` Event is emitted and `status.lastDriftRepair.objects` lists it; (b) a bootstrap ResourceQuota is deleted and recreated; (c) the release revision does not increase on a no-drift reconcile; (d) when the repair Upgrade fails, `Degraded=True` reason `DriftRepairFailed` and no rollback is attempted.
5. **Non-destructive namespace removal.** `[AC5]` passes: after removing an entry, the Namespace, its ResourceQuota/LimitRange/NetworkPolicy/RoleBinding and a test Pod still exist, `status.orphanedNamespaces` contains it, and an API-call recorder shows zero DELETE calls.
6. **Prerequisites block Ready, no install.** `[AC6]` passes: with the cert-manager CRD absent: `Ready=False`, `PrerequisitesSatisfied=False` reason `PrerequisitesMissing`, fake recorded zero `Install`/`Upgrade` calls, and zero objects with label `platform.kserveplatform.io/managed=true` exist. Same for Serverless/Knative and observability/ServiceMonitor cases.
7. **Uninstall safety.** `[AC7u]` passes: (a) deleting the CR while an InferenceService exists sets `UninstallBlocked` and the finalizer stays, unless annotation `platform.kserveplatform.io/allow-orphan-isvcs: "true"`; (b) without `delete-crds` the fake records `Uninstall(kserve-resources)` only; (c) with `platform.kserveplatform.io/delete-crds: "true"` the fake records exactly the ordered sequence `Upgrade(kserve-crd)` -> `Uninstall(kserve-resources)` -> `Uninstall(kserve-crd)`; the manifest of that finalizer-time `Upgrade(kserve-crd)` has **no** `helm.sh/resource-policy: keep` on CRDs, while every normal-reconcile render of `kserve-crd` (including with `delete-crds` set before deletion) has it; plus an explicit CRD delete is issued for any CRD still present.
8. **Operator chart.** `helm lint charts/kserve-platform-operator` exits 0. `helm template ... | yq 'select(.kind) | .kind' | sort -u` includes `CustomResourceDefinition`, `Deployment`, `ClusterRole`, `ClusterRoleBinding`, `ServiceAccount`, `Role`, `RoleBinding`. `make verify-chart-crds` exits 0.
9. **kind smoke test.** `make test-e2e` exits 0: creates kind from `hack/kind-config.yaml`, builds the operator image (`make docker-build IMG=kserve-platform-operator:e2e`) and `kind load`s it, installs pinned cert-manager (test fixture), installs the operator chart with `image.tag=e2e`, applies the local sample, `kubectl wait kserveplatform/default --for=condition=Ready --timeout=15m`, applies `sklearn-iris` in a team namespace, waits for ISVC Ready, and gets `{"predictions":[1,1]}` via `kubectl port-forward` to the predictor Service.

---

## Implementation Steps (milestones)

### M0: Spike and pins (gate for everything else)
- `hack/versions.env`: `KSERVE_VERSION=v0.21.0`, `CERT_MANAGER_VERSION`, `KIND_NODE_IMAGE`, `ENVTEST_K8S_VERSION`, `HELM_SDK=v4`.
- `hack/fetch-charts.sh`: `helm pull oci://ghcr.io/kserve/charts/{kserve-crd,kserve-resources} --version $KSERVE_VERSION` into `internal/helm/charts/<version>/`, verifies against committed `internal/helm/charts/SHA256SUMS` (digests above).
- Manual on kind with cert-manager: `helm install` both charts with `kserve.controller.deploymentMode=Standard` and `gateway.disableIngressCreation=true`; confirm the controller becomes Available, no Ingress/HTTPRoute is created, sklearn-iris predicts, and `helm uninstall` is clean (README Fas 0 L172).
- **Helm v4 SDK verification (record results in the ADR, fix field names in M2):** wait API (`WaitStrategy` vs `Wait bool`), rollback options, server-side-apply default, whether an unchanged-values `Upgrade` recreates deleted objects, how to read release status/`pending-*` and chart metadata, post-renderer interface signature. Also confirm the Helm v3 EOL date.
- `docs/adr/0001-operator-wraps-helm-sdk.md`.
- **Done when:** `bash hack/fetch-charts.sh` reproduces the committed SHA256SUMS and the manual checklist above is recorded in the ADR with pass/fail per item.

### M1: Scaffold, API and CRD (AC 1, 8 partially)
- `kubebuilder init` + `create api --group platform --version v1alpha1 --kind KServePlatform --namespaced=false`.
- `api/v1alpha1/kserveplatform_types.go`: types per Status design; `+kubebuilder:resource:scope=Cluster`; `namespaces[]` with `+listType=map`/`+listMapKey=name`; CEL: singleton name, downgrade rejection on `spec.version`; printer columns. The downgrade rule must **not** compare version strings (`"v0.21.10" < "v0.21.9"` lexically). It uses an ordinal map literal (version -> int) generated into `zz_versions.go` alongside the enum, e.g. `{'v0.21.0': 0, ...}[self] >= {...}[oldSelf]`; the controller `DowngradeRejected` guard uses the same ordinal via semver parsing as the backstop.
- Version enum: kubebuilder markers are static, so add `hack/gen-version-enum.go` (named step `make gen-version-enum`, run by `make manifests`) that writes `api/v1alpha1/zz_versions.go` with the `+kubebuilder:validation:Enum` marker and the version-ordinal CEL `+kubebuilder:validation:XValidation` marker, both from `SupportedVersions` sorted by semver; CI fails on diff.
- Samples `config/samples/platform_v1alpha1_kserveplatform_{local,enterprise}.yaml`; Makefile targets `GINKGO_FOCUS` passthrough, `test-e2e`, `kind-up/down`, `fetch-charts`, `chart-crds`, `verify-chart-crds`, `helm-lint`.
- **Done when:** `make manifests generate && make test GINKGO_FOCUS='\[AC1\]'` passes.

### M2: Helm engine abstraction and fake (AC 3, 7u groundwork)
- `internal/helm/client.go`: `Client` interface `{ Status, Install, Upgrade, Rollback, Uninstall, Manifest }`. All mutating calls are **non-blocking** (no Helm wait; field names per M0 findings), Secret storage in the operator namespace, `MaxHistory=10`.
- `internal/helm/versions.go` (SupportedVersions + deploymentMode translation table), `charts.go` (`go:embed`), `values.go` (pure merge of profile + mode + gpu/observability).
- `internal/helm/postrender.go`: adds label `platform.kserveplatform.io/managed=true` to all objects; always adds `helm.sh/resource-policy: keep` to CRDs during normal reconcile, regardless of `delete-crds`. A separate render mode (`StripKeep`), used only by the finalizer path, omits it.
- `internal/helm/fake/fake.go`: records calls, injects errors and `pending-*` states, applies a fixture manifest to envtest.
- **Done when:** `go test ./internal/helm/...` passes, covering local/enterprise x Raw/Serverless x gpu on/off, the translation table, and the keep annotation (present in normal mode, absent only in `StripKeep` mode).

### M3: Reconciler (AC 2-7u)
- Order: finalizer -> prereq checks -> `kserve-crd` (forward-only: install/upgrade, never rollback) -> `kserve-resources` -> readiness poll -> drift probe -> namespace bootstrap -> orphans -> status patch. `MaxConcurrentReconciles=1`.
- **Non-blocking Helm:** before any Install/Upgrade/Rollback, patch `Progressing=True` (reason `Installing`/`Upgrading`/`RollingBack`), issue the call without wait, return `RequeueAfter: 15s`. On requeue, check release status and readiness of Deployments in the KServe release namespace; when ready set `Progressing=False`, `Ready=True`. Readiness timeout (default 10m, flag) -> treated as failure.
- `upgrade.go`: version change -> Upgrade `kserve-crd` then `kserve-resources`. Failure of `kserve-resources` -> Rollback it to the last `deployed` revision, `UpgradeFailed`, Event `RolledBack`, record `status.lastFailedUpgrade`; no new attempt at that version until `metadata.generation` changes or the backoff expires; `kserve-crd` stays at the new version (CRDs are additive within one minor; documented). Failed first install -> Uninstall and retry with backoff, `InstallFailed`. `pending-install` past timeout -> uninstall-and-retry; `pending-upgrade`/`pending-rollback` past timeout -> rollback, `RecoveredPendingRelease`. Downgrade that bypassed CEL (e.g. CRD edited) -> controller guard, `DowngradeRejected`, no Helm call.
- `drift.go`: parse `Manifest(release)`, metadata-only GETs; on missing object or lost label -> Upgrade with same values (or SSA of the missing objects if M0 shows v4 Upgrade does not recreate them), Event + `lastDriftRepair`. On repair failure: `Degraded=True`, `DriftRepairFailed`, retry next reconcile, no rollback (nothing changed version-wise).
- `namespaces.go`: SSA (field manager `kserve-platform-operator`) of Namespace (labels only, no ownerReference), ResourceQuota, LimitRange, NetworkPolicy, RoleBinding to `kserve-platform-team-edit`. Orphans = label `platform.kserveplatform.io/bootstrapped-by=default` not in spec.
- Watches: Namespaces/ResourceQuota/LimitRange/NetworkPolicy/RoleBinding with the bootstrap label, and Deployments **only in the KServe release namespace** with the managed label; all mapped to `default`.
- Finalizer `platform.kserveplatform.io/uninstall`: if any InferenceService exists and `allow-orphan-isvcs` is not set -> `UninstallBlocked` (message lists count/namespaces), keep finalizer. Without `delete-crds`: uninstall `kserve-resources` only (CRDs stay, protected by keep). With `delete-crds: "true"`: Upgrade `kserve-crd` in `StripKeep` mode (the only place the keep annotation is removed), then uninstall `kserve-resources`, then uninstall `kserve-crd`, then explicitly delete any remaining `serving.kserve.io` CRDs. Namespaces are always kept.
- Tests: `internal/controller/{crd_validation,status,upgrade,drift,orphan,prereq,uninstall}_test.go` with `[ACn]` labels.
- **Done when:** `make test` passes and each `GINKGO_FOCUS='\[ACn\]'` for n=2..7u passes on its own.

### M4: Operator Helm chart and docs (AC 8)
- `charts/kserve-platform-operator/` with CRD in `templates/` (keep annotation), Deployment, ServiceAccount, RBAC, leader-election RBAC, `kserve-platform-team-edit` ClusterRole. `image.tag` set at release time (no digest pin before a release exists).
- RBAC, honestly: this is **effectively cluster-admin** (it creates ClusterRoles/ClusterRoleBindings, webhook configurations and CRDs, and needs `escalate`/`bind`). Generated from the rendered pinned charts by `hack/gen-chart-rbac.sh` plus: Secrets in the operator namespace (Helm storage), discovery/CRD read for prereq checks, `bind` on `kserve-platform-team-edit`, cert-manager `Issuer`/`Certificate` (rendered by kserve-resources), list InferenceServices (uninstall guard). No `*` resources.
- `docs/{architecture,compatibility,security,operations,troubleshooting}.md`; `security.md` states the blast radius above.
- **Done when:** AC 8 commands pass and `verify-chart-crds` runs in CI.

### M5: kind e2e and CI (AC 9)
- `hack/kind-config.yaml`, `hack/install-test-prereqs.sh` (cert-manager only), `test/e2e/` Ginkgo flow, `test/e2e/testdata/sklearn-iris.yaml` (CPU, pinned storageUri, small resources).
- `.github/workflows/ci.yaml`: lint, `make test`, helm lint, verify-chart-crds, `make test-e2e` (build + `kind load`). No GPU job.
- **Done when:** `make test-e2e` passes locally and in CI.

---

## Risks and Mitigations

| Risk | Mitigation |
|---|---|
| **CRD lifecycle**: Helm rollback does not revert CRDs; uninstalling `kserve-crd` deletes every InferenceService. | `kserve-crd` is forward-only; downgrades rejected (CEL + guard). Keep annotation always rendered during reconcile; stripped only by a finalizer-time `kserve-crd` Upgrade when `delete-crds` is set; explicit delete path tested (AC 7u). |
| **Upgrade/Rollback loop** exhausting the 10-revision history after a persistent upgrade failure. | `status.lastFailedUpgrade` + retry only on generation change or exponential backoff (AC 3 sub-case). |
| **Orphaned ISVCs**: uninstalling the KServe controller leaves ISVCs with KServe finalizers that never clear, blocking namespace deletion. | Uninstall blocked while ISVCs exist (`UninstallBlocked`) unless `allow-orphan-isvcs`; runbook in `docs/operations.md`. |
| **Helm pending-state locks** after a crash. | Timeouts per state; `pending-install` -> uninstall-and-retry; `pending-upgrade`/`pending-rollback` -> rollback. Fake-driven tests (AC 3). |
| **Long Helm ops starving the single worker.** | No Helm wait; `Progressing` + requeue polling. |
| **Helm v4 SDK behaviour differs from v3 assumptions** (SSA default, missing-object recreation, API field names). | M0 verification items; drift repair falls back to SSA of missing objects if needed. |
| **Ingress in Standard mode on kind**: KServe may create Ingress objects with no controller present. | Local profile sets `disableIngressCreation: true`; M0 confirms. |
| **Only one v0.21 patch published**, so no real upgrade path. | Enum `[v0.21.0]`; upgrade proven in envtest with injected versions; real upgrade e2e is a follow-up. |
| **Leader election**: two replicas running Helm concurrently. | Leader election on; Lease in operator namespace. |
| **RBAC breadth** (effectively cluster-admin). | Generated, committed, no wildcards; documented in `docs/security.md`. |
| **Values keys change between KServe versions.** | One translation table + table tests per SupportedVersion. |
| **README tension**: Helm-first primary deliverable (L28-34). | Justified in ADR; `charts/kserve-platform/` tracked as an open question. |

---

## Verification Steps

1. `make manifests generate fmt vet lint`: no diff, exit 0 (includes `gen-version-enum`).
2. `make test`, then each `make test GINKGO_FOCUS='\[ACn\]'` for AC1-AC7u.
3. `go test ./internal/helm/...`.
4. `helm lint charts/kserve-platform-operator && make verify-chart-crds`.
5. `make test-e2e`; capture the prediction and `kubectl get kserveplatform default -o yaml` in the PR.
6. Manual negative check on kind: `kubectl -n cert-manager scale deploy/cert-manager-webhook --replicas=0`, then `kubectl wait kserveplatform/default --for=jsonpath='{.status.conditions[?(@.type=="Ready")].reason}'=PrerequisitesMissing --timeout=2m`. Scale back to 1 and wait for `Ready=True`.
7. `docs/compatibility.md` lists tested Kubernetes/KServe versions and marks GPU and Serverless "not verified".

---

## ADR

- **Decision:** Go/kubebuilder operator with a cluster-scoped singleton `KServePlatform`. Uses the Helm v4 Go SDK for `kserve-resources` install/upgrade/rollback, treats `kserve-crd` as forward-only, drift = existence probe over the release manifest, non-blocking Helm calls with `Progressing` polling, non-destructive namespace bootstrap, uninstall guarded by ISVC presence. Packaged as `charts/kserve-platform-operator`. Pinned to KServe v0.21.0.
- **Drivers:** correct rollback with minimal custom code; envtest testability via a fake Helm interface; drift repair without release-history bloat.
- **Alternatives considered:** (B) render + SSA with inventory; (C) raw manifests, invalidated; (D) Flux `HelmRelease`, rejected (runtime Flux dependency, conflicts with check-not-install prereqs, loses control of the status surface); (A2) runtime OCI pull, deferred; (R2) subdirectory layout, rejected.
- **Antithesis (Architect), acknowledged:** spec L48 says "render and apply", which Option B matches literally; B avoids Helm `pending-*` locks and revision growth; Helm rollback does not cover CRDs anyway.
- **Synthesis / why chosen:** Helm release semantics are kept where they deliver value (rollback of `kserve-resources`, `helm list` visibility) and explicitly not relied on where they don't (CRDs are forward-only; pending states have defined recovery; revisions only grow on real drift). SSA dry-run is the follow-up path toward B for field-level drift.
- **Consequences:** effectively cluster-admin RBAC; one operator release per KServe patch; drift covers missing objects/labels, not field edits; Helm release Secrets in the operator namespace are state to back up; deleting the CR is blocked while ISVCs exist.
- **Follow-ups:** SSA dry-run field-level drift; optional `spec.chartRepository`; Serverless e2e with Knative on kind; GPU runner job; real patch upgrade e2e when v0.21.1 ships; revisit v3 vs v4 if M0 finds blockers; decide on README's Helm-only `charts/kserve-platform`.

---

## Ustalenia

- The CRD is a cluster-scoped `KServePlatform` desired-state resource. Source: spec L26, L64.
- The controller is Go + kubebuilder and wraps pinned KServe Helm charts. Source: spec L27, L47-48.
- The operator is packaged as a Helm chart, `helm lint` passing. Source: spec L28, L49, L70.
- Minimal spec fields: version, profile, deploymentMode, gpu.enabled, observability.enabled, namespaces[]. Source: spec L36-42.
- Status carries Ready, installed version, prereq results, drift/rollback reasons, Orphaned. Source: spec L44, L65.
- One pinned KServe minor; a `spec.version` change is an upgrade. Source: spec L50, L61.
- Prerequisites are checked and reported, never installed. Source: spec L51, L58, L69.
- Non-goals: training pipelines, mandatory registry, identity platform, driver install, prereq install, TeamEnvironment CRD, GPU verification, multiple minors. Source: spec L55-61.
- Charts at v0.21.0 are `kserve-crd` + `kserve-resources`; `kserve` does not exist at v0.21.0; deploymentMode values are `Standard`/`Knative`. Source: `helm pull`/`helm show chart` run 2026-12-29 (see Verified facts).
- README requires pinning charts/images and no `latest`. Source: README L114-115. It does not mention air-gapped installs.
- cert-manager, ingress/gateway, Knative are explicit dependencies. Source: README L120-121.
- The README makes Helm-first the primary deliverable; an operator must be justified. Source: README L28-34.
- GPU is an integration point; drivers are not installed. Source: README L128-141.
- Profiles are configuration layers. Source: README L145-159.
- CPU environments do not verify GPU; keep verification levels separate. Source: README L251-253, L305-315.

## Następny krok

Start M0 by pinning the charts: create `hack/versions.env` (`KSERVE_VERSION=v0.21.0`), `hack/fetch-charts.sh`, and `internal/helm/charts/SHA256SUMS` with the two digests under Verified facts.

This plan is pending approval. Nothing above runs until the user approves execution. After approval and the step above, the rest of M0 (manual kind checklist, Helm v4 SDK verification items) must finish before M1 starts.

---

## Changelog

### Iteration 2 (2026-12-29)
- Chart facts re-verified with helm v4.3.3: `kserve` -> `kserve-resources`; pin v0.21.0; digests recorded; enum `[v0.21.0]` because no second patch exists; deploymentMode translation table (`RawDeployment->Standard`, `Serverless->Knative`).
- Resolved keep-annotation vs `delete-crds` contradiction (conditional post-renderer + explicit CRD delete); added `UninstallBlocked` ISVC guard and AC 7u.
- `kserve-crd` forward-only; downgrade rejection (CEL + guard); recovery for failed first install and `pending-*` states.
- Blocking Helm wait replaced by `Progressing` + requeue polling; Helm v4 API details moved to M0 verification; drift-repair failure behaviour defined.
- New Status design (five fixed conditions, observedGeneration, drift as Event + `lastDriftRepair`, installedVersion from appVersion).
- Added Option D (Flux) with rejection rationale; Architect antithesis and synthesis in ADR.
- Added Non-Goals section.
- Non-blocking: corrected README citation for Principle 5; unverified claims marked as M0 items; `[ACn]` labels; AC 6 asserts zero managed objects; verification step 6 fixed to cert-manager-webhook with a wait; e2e builds and `kind load`s the image; RBAC described as effectively cluster-admin with extra kinds; envtest fakes Deployment status; named enum codegen step; `listType=map`; Deployment watch scoped to release namespace; new risks (orphaned ISVCs, ingress on kind).
- `Następny krok` first line is now a single action.

### Iteration 2 improvements after consensus (Architect APPROVE, Critic APPROVE)
- (Architect C1) `status.lastFailedUpgrade`; no retry after `UpgradeFailed` until generation change or exponential backoff; AC 3 sub-case and risk row.
- (Architect C2) Keep annotation always rendered on CRDs in normal reconcile; stripped only by a finalizer-time `kserve-crd` Upgrade (`StripKeep`) when `delete-crds` is set. M2 and M3 finalizer text made consistent.
- (Architect C3) CEL downgrade rule uses a generated version-ordinal map in `zz_versions.go`, not string comparison; AC 1 tests a `v0.21.10` vs `v0.21.9` pair.
- (Architect minor) `installedVersion` read from the latest `deployed` revision only.
- (Critic) AC 7u(c) asserts the ordered sequence `Upgrade(kserve-crd)` -> `Uninstall(kserve-resources)` -> `Uninstall(kserve-crd)`.
- (Critic) `Następny krok`: first line is one action with an accurate label; states that nothing runs until the user approves execution.
- Option D reasons (1) and (2) de-duplicated.
