#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
    printf '%s\n' "Usage: $0 IMAGE_TAG" >&2
    exit 2
fi

root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
revision=$(git -C "$root" rev-parse --verify HEAD)
staging=$(mktemp -d "${TMPDIR:-/tmp}/cloud-manager-image.XXXXXX")
trap 'rm -rf -- "$staging"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

git clone --quiet --depth=1 --no-local --no-tags --single-branch -- "$root" "$staging/source"
source="$staging/source"
if [ "$(git -C "$source" rev-parse HEAD)" != "$revision" ]; then
    printf '%s\n' "Repository HEAD changed while preparing the image source" >&2
    exit 1
fi
git -C "$source" remote remove origin
docker build --file "$source/reference/with-cloud-manager/deploy/container/Dockerfile" \
    --build-arg CLOUD_MANAGER_NODE_IMAGE --build-arg CLOUD_MANAGER_GO_IMAGE --build-arg GOPROXY \
    --build-arg "REVISION=$revision" --tag "$1" "$source"
