# Compatibility and verification status

| Item | Value | Status |
|---|---|---|
| KServe | v0.21.0 (single supported minor; `spec.version` enum is generated from `SupportedVersions`) | Charts pulled and SHA256-pinned. |
| Charts | `kserve-crd`, `kserve-resources` (OCI `ghcr.io/kserve/charts`). The `kserve` chart does not exist at v0.21.0. | Verified at planning time. |
| Helm SDK | v4 | Behaviour (server-side-apply default, recreation of missing objects on unchanged `Upgrade`, wait API) taken from source reading only; not verified at runtime. |
| Kubernetes | kind node image / envtest versions in `hack/versions.env` | Not verified end to end. |
| cert-manager | Required prerequisite (checked, never installed) | e2e fixture only. |
| Deployment modes | `RawDeployment`, `Serverless` (needs Knative + Istio, checked not installed) | Serverless not verified. |
| GPU | `gpu.enabled` sets quota and an informational capacity check | **Not verified.** No GPU job exists; CPU tests prove nothing about GPU/CUDA. NVIDIA drivers are not installed by the operator. |

Not yet run: a kind end-to-end test of this chart and operator. Unit/envtest results do not
substitute for it. Only one v0.21 patch is published, so a real upgrade path has not been
exercised (upgrade logic is tested with injected versions only).
