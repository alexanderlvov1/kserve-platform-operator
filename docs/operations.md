# Operations

## Install

```sh
helm install kserve-platform-operator charts/kserve-platform-operator \
  -n kserve-platform-system --create-namespace --set image.tag=<tag>
kubectl apply -f config/samples/platform_v1alpha1_kserveplatform_local.yaml
kubectl get kserveplatform default -o wide
```

cert-manager must already be installed. The operator installs three Helm releases: `kserve-crd`,
`kserve-resources` and, once KServe is Ready, `kserve-runtime-configs` (the ClusterServingRuntimes),
so no extra runtime install is needed. Check `status.conditions` and `status.prerequisites[]`.

## Upgrade

Change `spec.version` to a supported newer version (downgrades are rejected). `kserve-crd` is
upgraded first and never rolled back; a failed `kserve-resources` upgrade is rolled back
automatically (`Degraded=True`, reason `UpgradeFailed`, `status.lastFailedUpgrade`), as is
`kserve-runtime-configs`. A new attempt needs a generation change or backoff expiry, and a failed
`kserve-crd` upgrade is retried the same way. New KServe patch versions need a new operator release.

## Uninstall

- Deleting the CR is blocked while InferenceServices exist (`UninstallBlocked`). Delete them, or
  annotate `platform.kserveplatform.io/allow-orphan-isvcs: "true"` (orphaned ISVCs keep KServe
  finalizers that never clear and can block namespace deletion).
- CRDs are kept by default. To remove them, set `platform.kserveplatform.io/delete-crds` to the
  object's UID, which also deletes every InferenceService:
  `kubectl annotate kserveplatform default platform.kserveplatform.io/delete-crds=$(kubectl get kserveplatform default -o jsonpath='{.metadata.uid}')`.
  Any other value, including `"true"`, is ignored and a Warning Event `DeleteCRDsIgnored` says so.
- Uninstall order is `kserve-runtime-configs`, `kserve-resources`, then (with delete-crds) `kserve-crd`.
- Namespaces are never deleted. `helm uninstall` of the operator chart keeps the CRD
  (`helm.sh/resource-policy: keep`).

## Backup

Helm release Secrets in the operator namespace are state; back them up with the CR.

## Chart maintenance

`make chart-crds`, `bash hack/gen-chart-rbac.sh`, `make verify-chart-crds`, `make helm-lint`.
Run `verify-chart-crds` in CI.

## GPU e2e tests

See [gpu.md](gpu.md) for what vendor neutrality means. Two targets, both parameterised by `GPU_RESOURCE`:

- `make test-e2e-gpu-fake` (default `GPU_RESOURCE=amd.com/gpu`): creates/deletes the dedicated kind cluster like
  `make test-e2e`, patches a node's status to advertise the resource, bootstraps a team namespace with a GPU quota,
  schedules a pause pod requesting 1, and checks quota usage, node allocation, and that a second pod stays Pending.
  The node patch is removed afterwards. **This is not hardware verification.**
- `make test-e2e-gpu` (default `GPU_RESOURCE=nvidia.com/gpu`): runs against the **current kubectl context** and never
  creates a cluster. If no node reports allocatable > 0 for the resource it prints `SKIP: ...` and exits 0 (a skip is
  not a pass). Otherwise it installs the operator if missing (cert-manager fixture plus the chart; the image named by
  `OPERATOR_IMAGE`, default `kserve-platform-operator:e2e`, must be loadable by the cluster, for example
  `make docker-build IMG=kserve-platform-operator:e2e && minikube image load kserve-platform-operator:e2e`), applies
  the singleton `KServePlatform` (`gpu.enabled`, `gpu.resourceName`, namespace `gpu-team` with a GPU quota of 2; this
  overwrites a spec you already have, and the platform and namespace are deleted afterwards only if the test created
  them), then runs a pod requesting 1 GPU that executes `GPU_VERIFY_CMD` and requires exit 0 and non-empty output.

| Env | Default | Note |
|---|---|---|
| `GPU_RESOURCE` | `nvidia.com/gpu` (real), `amd.com/gpu` (fake) | extended resource name |
| `GPU_VERIFY_CMD` | `nvidia-smi -L` for `nvidia.com/gpu`; `rocm-smi --showid` for `amd.com/gpu` | required for any other resource |
| `GPU_TEST_IMAGE` | `nvidia/cuda:12.4.1-base-ubuntu22.04` for `nvidia.com/gpu` | required for any other resource (for AMD a ROCm image that ships `rocm-smi`); the NVIDIA image is hundreds of MB; no model is downloaded |
| `OPERATOR_IMAGE` | `kserve-platform-operator:e2e` | real path only |

Running on a user-provided minikube: `minikube start --driver=docker --container-runtime=docker --gpus all` needs the
NVIDIA Container Toolkit on the host and a visible GPU; check the minikube GPU documentation for your version on whether the device plugin is deployed for you;
if the node does not advertise the resource, install the vendor device plugin yourself. Confirm with
`kubectl get nodes -o custom-columns=N:.metadata.name,G:.status.allocatable.nvidia\\.com/gpu` before running
`make test-e2e-gpu`. A 6 GB card is enough for `nvidia-smi -L`; it says nothing about whether a given model fits.

WSL2 caveats: the NVIDIA driver lives on the Windows host and WSL2 exposes the GPU through `/usr/lib/wsl`, which
needs Docker with the NVIDIA runtime inside WSL2 and a minikube/device-plugin setup that supports it. The NVIDIA GPU
Operator is a poor fit there because it manages the driver and container toolkit, which on WSL2 belong to the Windows
host; the plain NVIDIA device plugin is the simpler route. VRAM size is not the reason. Whether a WSL2 GPU is advertised
as `nvidia.com/gpu` depends on that setup.

Image availability: the real path installs the operator chart with image `kserve-platform-operator:e2e`, which exists only
in your local Docker. Load it into the cluster first (`make docker-build IMG=kserve-platform-operator:e2e &&
minikube image load kserve-platform-operator:e2e`); otherwise the pod stays in `ErrImagePull`/`ImagePullBackOff`, the
`KServePlatform` never becomes Ready, and the operator Deployment never becomes Available. The test waits up to 2m for the
Deployment and fails with this hint. If a `KServePlatform` was left behind while the operator was down, its finalizer
keeps it in `Terminating` until the operator runs again.

Recorded result (maintainer-run, reported to the authors, full verbose log not reviewed): `make test-e2e-gpu` on
WSL2 with an RTX 4050 (6 GB) and minikube configured with GPU support, 16 GB RAM and 4 CPUs: 2 real specs passed
(`KServePlatform` Ready with the GPU prerequisite satisfied; pod requesting 1 `nvidia.com/gpu` ran `nvidia-smi -L` and exited 0).
The 4 other specs are the fake-resource specs, which run under `make test-e2e-gpu-fake` and are reported as skipped here.
Exact minikube, device-plugin and driver versions were not recorded. Not verified: AMD and Intel are covered only by the
fake path and envtest; no serving runtime (CUDA or ROCm image) has been run with an InferenceService on a GPU.
