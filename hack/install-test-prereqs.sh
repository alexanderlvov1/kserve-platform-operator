#!/usr/bin/env bash
# Installs test-only prerequisites (cert-manager) on the current kubectl context.
# This is a test fixture; the operator itself never installs cert-manager.
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck disable=SC1091
source hack/versions.env

kubectl ${KUBE_CONTEXT:+--context "$KUBE_CONTEXT"} apply -f "https://github.com/cert-manager/cert-manager/releases/download/${CERT_MANAGER_VERSION}/cert-manager.yaml"
for d in cert-manager cert-manager-cainjector cert-manager-webhook; do
  kubectl ${KUBE_CONTEXT:+--context "$KUBE_CONTEXT"} -n cert-manager rollout status "deploy/${d}" --timeout=5m
done
