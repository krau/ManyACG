#!/usr/bin/env bash
# Build the manyacg binary with libvips inside Docker.
#   ./scripts/build.vips.sh [out-dir]            # static (musl): pulls prebuilt vips image
#   ./scripts/build.vips.sh --from-source [out]  # static (musl): full build from source
#   ./scripts/build.vips.sh --dynamic [out]      # dynamic (Debian 13 glibc + libvips 8.16, supports vision/dlopen)
# Output: <out-dir>/manyacg. VIPS_BASE_IMAGE overrides the prebuilt image.
set -euo pipefail

cd "$(dirname "$0")/.."

out="${1:-dist}"
if [ "${1:-}" = "--from-source" ]; then
    dockerfile="scripts/Dockerfile.vips"
    out="${2:-dist}"
    mode="static from source"
elif [ "${1:-}" = "--dynamic" ]; then
    dockerfile="scripts/Dockerfile.vips.dynamic"
    out="${2:-dist}"
    mode="dynamic (Debian 13 glibc + libvips 8.16)"
else
    dockerfile="scripts/Dockerfile.build"
    mode="static prebuilt image (${VIPS_BASE_IMAGE:-acherkrau/libvips-static:8.17.2})"
fi
mkdir -p "$out"

echo "Building ($mode)..."
docker buildx build \
    --platform linux/amd64 \
    --build-arg "BUILT_AT=$(date +'%F %T %z')" \
    --build-arg "GIT_COMMIT=$(git log --pretty=format:%h -1 2>/dev/null || echo unknown)" \
    --build-arg "VERSION=$(git describe --abbrev=0 --tags 2>/dev/null || echo dev)" \
    --target exporter \
    --output "type=local,dest=${out}" \
    -f "$dockerfile" \
    .

echo "Built: ${out}/manyacg"
