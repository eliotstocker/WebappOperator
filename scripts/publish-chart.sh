#!/usr/bin/env bash
set -euo pipefail

# publish-chart.sh: Packages and pushes the Helm chart to GHCR as an OCI artifact.
# Usage: ./scripts/publish-chart.sh <version>

VERSION="${1:-}"

if [ -z "$VERSION" ]; then
  echo "Error: Version argument missing" >&2
  exit 1
fi

# Strip optional leading 'v'
VERSION="${VERSION#v}"

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO="${GITHUB_REPOSITORY:-eliotstocker/webapp-operator}"
OWNER_LOWER=$(echo "${REPO%%/*}" | tr '[:upper:]' '[:lower:]')
CHART_DIR="${REPO_ROOT}/charts/webapp-operator"
CHART_REGISTRY="oci://ghcr.io/${OWNER_LOWER}/charts"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Linting, packaging, and pushing Helm chart: ${CHART_REGISTRY}/webapp-operator:${VERSION}"

helm lint "$CHART_DIR"
helm package "$CHART_DIR" --version "$VERSION" --app-version "$VERSION" --destination "$TMP_DIR"
helm push "${TMP_DIR}/webapp-operator-${VERSION}.tgz" "$CHART_REGISTRY"
