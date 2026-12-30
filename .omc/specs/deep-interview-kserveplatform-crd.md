# Deep Interview Spec: KServePlatform CRD and Operator

## Metadata
- Interview ID: n/a (state tool unavailable; state kept in conversation)
- Rounds: 6 (plus Round 0 topology)
- Final Ambiguity Score: 16%
- Type: greenfield (repo contains only README.md, LICENSE, skills-lock.json)
- Generated: 2026-12-29
- Threshold: 0.2
- Threshold Source: default
- Initial Context Summarized: no
- Status: PASSED

## Clarity Breakdown
| Dimension | Score | Weight | Weighted |
|-----------|-------|--------|----------|
| Goal Clarity | 0.90 | 0.40 | 0.360 |
| Constraint Clarity | 0.75 | 0.30 | 0.225 |
| Success Criteria | 0.85 | 0.30 | 0.255 |
| **Total Clarity** | | | **0.84** |
| **Ambiguity** | | | **0.16** |

## Topology
| Component | Status | Description | Coverage / Deferral Note |
|-----------|--------|-------------|--------------------------|
| CRD / API type | active | Cluster-scoped `KServePlatform` desired-state resource | Spec fields and status defined (Goal, AC 1-2) |
| Controller / reconciler | active | Go + kubebuilder controller wrapping pinned KServe Helm charts | Install, upgrade, rollback, drift (AC 3-6) |
| Packaging & install | active | Helm chart for CRD, controller Deployment, RBAC | One pinned KServe minor, prereqs checked only (AC 7) |
| Validation & tests | active | envtest lifecycle tests plus kind smoke test | AC 3-6, 8 |

No components deferred.

## Goal
Deliver a Go (kubebuilder) operator, shipped as a Helm chart, that manages a KServe model-serving platform through one cluster-scoped `KServePlatform` custom resource. The controller renders and applies pinned upstream KServe Helm charts and adds the lifecycle behavior Helm alone lacks: status conditions, drift repair, and ordered upgrade with automatic rollback. It must be developable and demonstrable locally on kind with no GPU.

Minimal `KServePlatform.spec`:
- `version`: KServe version (one pinned minor supported initially)
- `profile`: `local` | `enterprise`
- `deploymentMode`: `RawDeployment` | `Serverless`
- `gpu.enabled`: boolean, no hardcoded GPU model
- `observability.enabled`: ServiceMonitor plus Grafana dashboard
- `namespaces[]`: team namespaces to bootstrap with RBAC, ResourceQuota, LimitRange, NetworkPolicy

`status` carries: conditions (incl. `Ready`), installed version, prerequisite check results, drift/rollback reasons, and `Orphaned` namespace reports. The CRD's justification (per README) is this lifecycle/status value, not duplicating Helm values.

## Constraints
- Language/framework: Go with kubebuilder.
- Install mechanism: render and apply upstream KServe Helm charts pinned by version; do not reimplement the install.
- Operator packaged as a Helm chart (CRD, controller Deployment, RBAC).
- One KServe minor version supported initially, pinned in the chart; a `spec.version` change is an upgrade.
- Prerequisites (cert-manager, Istio/Gateway) are checked and reported in status, not installed.
- Must run locally without a GPU cluster; CPU/Mac tests must not claim to verify CUDA/GPU behavior.
- Repo scope per README: platform install/config/policy/ops, no dependency on a specific MLOps repo or model pipeline.

## Non-Goals
- Model training pipelines, a mandatory model registry, a specific identity platform.
- Installing NVIDIA drivers on arbitrary distributions.
- Installing cert-manager or the networking layer.
- A separate `TeamEnvironment` CRD (namespace bootstrap lives in `namespaces[]`).
- Verifying GPU function in tests.
- Multiple simultaneous KServe minor versions in v1.

## Acceptance Criteria
- [ ] `KServePlatform` CRD is cluster-scoped, with the spec fields above validated by schema.
- [ ] Status exposes `Ready` condition, installed version, and prerequisite check results.
- [ ] envtest (fake Helm client): a failed upgrade yields `Ready=False`, reason `UpgradeFailed`, and the previous release restored.
- [ ] envtest: a manually deleted managed resource is restored on the next reconcile (drift repair).
- [ ] envtest: removing an entry from `namespaces[]` leaves the namespace and workloads untouched and reports `Orphaned` in status; nothing is deleted.
- [ ] Missing prerequisites are reported in status and block `Ready`, with no automatic installation.
- [ ] Operator Helm chart installs CRD, controller and RBAC; `helm lint` passes.
- [ ] On a local kind cluster, applying a `local`-profile, `RawDeployment` `KServePlatform` reaches `Ready=True`, and a sample CPU sklearn `InferenceService` answers a prediction request (smoke test).

## Assumptions Exposed & Resolved
| Assumption | Challenge | Resolution |
|------------|-----------|------------|
| An operator is warranted | README says it must be justified over Helm + GitOps (Contrarian, Round 5) | Justified by status, drift repair, upgrade/rollback orchestration |
| One CRD covers platform and teams | Alternative: separate `TeamEnvironment` CRD | Single `KServePlatform` with `namespaces[]` |
| Controller should reimplement install | Alternative: raw manifests or wrap charts | Wrap pinned upstream Helm charts |
| Controller should install prerequisites | Alternative: install cert-manager/Istio | Check and report only |
| Removing a namespace entry deletes it | Safety of workloads | Non-destructive; report `Orphaned` |

## Technical Context
Greenfield. The repo holds only README.md (Swedish), LICENSE, and skills-lock.json. README states the primary deliverable is a Helm-based platform with an operator as an extension goal, plus local and enterprise profiles, GPU scheduling hooks, namespace bootstrap, observability, and upgrade/rollback docs.

## Open Assumptions
- Exact KServe minor version to pin is not decided (default: latest stable at implementation time).
- Behavior for `profile` differences (local vs enterprise values) is not specified beyond naming.
- Serverless mode prerequisites (Knative) are assumed reported like other prerequisites.
- Whether `observability.enabled` requires Prometheus Operator CRDs present (default: checked as a prerequisite).
- GPU vendor neutrality is by resource name only (`spec.gpu.resourceName`); device plugins and vendor-specific serving runtime images are not chosen or installed by the operator (see docs/gpu.md).

## Ontology (Key Entities)
| Entity | Type | Fields | Relationships |
|--------|------|--------|---------------|
| KServePlatform | core domain | version, profile, deploymentMode, gpu, observability, namespaces[], status | Reconciled by Controller; installs KServe Helm chart |
| Controller | core domain | reconciler, Helm client | Owns KServePlatform lifecycle |
| KServe Helm chart | external system | pinned version | Applied by Controller |
| Operator Helm chart | supporting | CRD, Deployment, RBAC | Installs Controller and CRD |
| kind cluster | supporting | local profile | Hosts smoke test |
| sample InferenceService | supporting | sklearn CPU model | Verifies platform Ready |

## Ontology Convergence
| Round | Entity Count | New | Changed | Stable | Stability Ratio |
|-------|-------------|-----|---------|--------|----------------|
| 1 | 1 | 1 | - | - | - |
| 2 | 3 | 2 | 0 | 1 | 33% |
| 3 | 5 | 2 | 0 | 3 | 100% of prior |
| 4 | 6 | 1 | 0 | 5 | 100% of prior |
| 5 | 6 | 0 | 0 | 6 | 100% |
| 6 | 6 | 0 | 0 | 6 | 100% |

## Interview Transcript
<details>
<summary>Full Q&A (6 rounds + Round 0)</summary>

### Round 0
**Q:** Topology of 4 components (CRD, controller, packaging, tests)?
**A:** Looks right.

### Round 1
**Q:** What does one CRD instance represent?
**A:** One cluster-scoped KServePlatform. **Ambiguity:** 76% (Goal 0.45, Constraints 0.10, Criteria 0.10)

### Round 2
**Q:** Go + kubebuilder wrapping KServe Helm charts?
**A:** Yes. **Ambiguity:** 64.5% (0.55, 0.35, 0.10)

### Round 3
**Q:** Done = kind + Ready condition + sample model smoke test, plus envtest?
**A:** Yes. **Ambiguity:** 46% (0.60, 0.45, 0.55)

### Round 4
**Q:** Helm chart packaging, one pinned version, auto-rollback, prereqs checked only?
**A:** Yes. **Ambiguity:** 33.7% (0.72, 0.65, 0.60)

### Round 5
**Q:** Minimal spec fields; value lives in status (Contrarian check)?
**A:** Yes. **Ambiguity:** 25.5% (0.85 approx, 0.70, 0.65)

### Round 6
**Q:** Lifecycle acceptance: rollback, drift repair, non-destructive namespace removal in envtest?
**A:** Yes. **Ambiguity:** 16% (0.90, 0.75, 0.85)
</details>
