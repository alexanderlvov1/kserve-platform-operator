# GPU support and vendor neutrality

Vendor neutrality in this operator is by **resource name only**. `spec.gpu.resourceName` (default `nvidia.com/gpu`)
is any Kubernetes extended resource name, for example `nvidia.com/gpu`, `amd.com/gpu` or `gpu.intel.com/i915`. The
CRD requires the `domain/name` form and rejects names in `kubernetes.io` (including subdomains) and names starting
with `requests.`. When `spec.gpu.enabled` is true the operator uses the name for exactly two things:

1. an informational prerequisite `GPUCapacityAdvertised` (true if some node reports non-zero capacity for the
   resource; false does not block `Ready`), and
2. the `requests.<resourceName>` entry of each bootstrapped namespace's ResourceQuota (from `namespaces[].quota.gpu`).

What the operator does **not** do:

- It installs no drivers and no device plugin. A real GPU workload needs the vendor stack on the nodes: NVIDIA
  driver plus container toolkit plus device plugin (or GPU Operator), the AMD ROCm driver plus AMD device plugin, or
  the Intel GPU driver plus Intel device plugin.
- It picks no serving runtime images. CUDA images do not run on AMD and ROCm images do not run on NVIDIA. Choose
  runtimes and images that match your hardware in your `ClusterServingRuntime`/`InferenceService`.
- It does not verify that a granted GPU works. The capacity check only reads node status.

Apple Silicon / Metal is not usable: there is no Kubernetes device plugin exposing it to Linux containers.

Verification status: see [compatibility.md](compatibility.md) and the GPU e2e section of [operations.md](operations.md).
The `[AC11]` envtest specs cover nvidia, AMD and Intel resource names with the fake Helm client and fake nodes;
`make test-e2e-gpu-fake` covers scheduler and quota accounting on kind with a faked resource; neither is hardware
verification, and `make test-e2e-gpu` has been run once, passing, on an NVIDIA RTX 4050 under WSL2 with minikube (maintainer-reported); it has not been run on AMD or Intel hardware.
