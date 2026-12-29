# Operations

## Install

```sh
helm install kserve-platform-operator charts/kserve-platform-operator \
  -n kserve-platform-system --create-namespace --set image.tag=<tag>
kubectl apply -f config/samples/platform_v1alpha1_kserveplatform_local.yaml
kubectl get kserveplatform default -o wide
```

cert-manager must already be installed. Check `status.conditions` and `status.prerequisites[]`.

## Upgrade

Change `spec.version` to a supported newer version (downgrades are rejected). `kserve-crd` is
upgraded first and never rolled back; a failed `kserve-resources` upgrade is rolled back
automatically (`Degraded=True`, reason `UpgradeFailed`, `status.lastFailedUpgrade`). A new attempt
needs a generation change or backoff expiry. New KServe patch versions need a new operator release.

## Uninstall

- Deleting the CR is blocked while InferenceServices exist (`UninstallBlocked`). Delete them, or
  annotate `platform.kserveplatform.io/allow-orphan-isvcs: "true"` (orphaned ISVCs keep KServe
  finalizers that never clear and can block namespace deletion).
- CRDs are kept by default; `platform.kserveplatform.io/delete-crds: "true"` removes them, which
  deletes every InferenceService.
- Namespaces are never deleted. `helm uninstall` of the operator chart keeps the CRD
  (`helm.sh/resource-policy: keep`).

## Backup

Helm release Secrets in the operator namespace are state; back them up with the CR.

## Chart maintenance

`make chart-crds`, `bash hack/gen-chart-rbac.sh`, `make verify-chart-crds`, `make helm-lint`.
Run `verify-chart-crds` in CI.
