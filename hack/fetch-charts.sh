#!/usr/bin/env bash
# Pulls pinned KServe charts and verifies them against internal/helm/charts/SHA256SUMS.
# Use `UPDATE_SUMS=1 bash hack/fetch-charts.sh` to (re)generate SHA256SUMS.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck disable=SC1091
source "$ROOT/hack/versions.env"
DEST="$ROOT/internal/helm/charts/$KSERVE_VERSION"
SUMS="$ROOT/internal/helm/charts/SHA256SUMS"
mkdir -p "$DEST"
for chart in kserve-crd kserve-resources kserve-runtime-configs; do
  rm -f "$DEST/$chart-${KSERVE_VERSION#v}.tgz" "$DEST/$chart-$KSERVE_VERSION.tgz"
  helm pull "oci://ghcr.io/kserve/charts/$chart" --version "$KSERVE_VERSION" --destination "$DEST"
done
cd "$ROOT/internal/helm/charts"
if [ "${UPDATE_SUMS:-0}" = "1" ]; then
  sha256sum "$KSERVE_VERSION"/*.tgz > SHA256SUMS
  echo "SHA256SUMS updated"
else
  sha256sum -c SHA256SUMS
fi
