# Compatibility and verification status

| Item | Value | Status |
|---|---|---|
| KServe | v0.21.0 (single supported minor; `spec.version` enum is generated from `SupportedVersions`) | Charts pulled and SHA256-pinned. |
| Charts | `kserve-crd`, `kserve-resources`, `kserve-runtime-configs` (OCI `ghcr.io/kserve/charts`). The `kserve` chart does not exist at v0.21.0. | Verified at planning time. |
| Helm SDK | v4 | Install, drift-repair `Upgrade` (recreates deleted objects, verified) and uninstall verified on kind with the real Helm v4 client. Server-side-apply default, wait API, rollback not verified at runtime (rollback only in envtest with a fake). |
| Kubernetes | kind node image / envtest versions in `hack/versions.env` | kind `kindest/node:v1.34.0` verified end to end (local profile, RawDeployment, CPU). |
| cert-manager | Required prerequisite (checked, never installed) | e2e fixture only. |
| Observability | `observability.enabled` applies a ServiceMonitor and a Grafana dashboard ConfigMap; needs the Prometheus Operator CRDs | Verified in envtest only (CRD fixture); not run against a real Prometheus or Grafana. The ServiceMonitor selector was checked against the rendered `kserve-resources` chart. |
| Deployment modes | `RawDeployment`, `Serverless` (needs Knative + Istio, checked not installed) | Serverless not verified. |
| GPU | `gpu.enabled` sets quota and an informational capacity check | **Hardware: NVIDIA verified once (see operations.md); AMD/Intel not verified.** `spec.gpu.resourceName` is validated as a domain-qualified extended resource name (envtest, any vendor: nvidia.com/gpu, amd.com/gpu, gpu.intel.com/i915). `make test-e2e-gpu-fake` checks quota and scheduler accounting against a *faked* node resource on kind; it proves nothing about drivers, device plugins or CUDA/ROCm. `make test-e2e-gpu` (real GPU, current kubectl context) passed 2 of 2 real specs once on WSL2 with an RTX 4050 (6 GB) and a user-provided minikube (maintainer-reported; versions not recorded; see operations.md). It runs `nvidia-smi -L` in a pod that requested 1 GPU; it does not test GPU model serving. Drivers and device plugins are not installed by the operator; see [gpu.md](gpu.md). |

`make test-e2e` runs on kind (install, Ready, sklearn-iris prediction) with the operator alone. KServe v0.21.0
ClusterServingRuntimes come from a third chart, `kserve-runtime-configs`, which the operator installs after
`kserve-resources` is Ready. Only one v0.21 patch is published, so a real upgrade path has not been
exercised (upgrade logic is tested with injected versions only).
