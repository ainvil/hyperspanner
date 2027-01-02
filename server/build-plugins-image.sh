#!/bin/sh
# Builds the container image of the plugin host: build-plugins-image.sh <version> <name of the image> <folder with the release>
# It has the runner's program of that release, which install/build-linux.sh has built of the same version.
set -eu
version=$1
image=$2
release=$(cd "$3" && pwd)
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

tar -xzf "$release/hyperspanner-linux-x64.tar.gz" -C "$stage" ./hyperspanner-runner ./THIRD_PARTY.md ./LICENSE-go.txt
mkdir "$stage/state"
chmod -R a+rX "$stage" # whatever the umask is, the image's user can read the files

# The label links the package on GitHub to the repo.
docker build --platform linux/amd64 --file server/Dockerfile.plugins --tag "$image" \
  --label org.opencontainers.image.source=https://github.com/ainvil/hyperspanner \
  --label "org.opencontainers.image.revision=$version" "$stage"
