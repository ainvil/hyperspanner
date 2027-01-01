#!/bin/sh
# Builds the container image of the server: build-image.sh <version> <name of the image> <folder with the release>
# The release is what install/build-linux.sh and install/build-mac.sh have built of the same version.
set -eu
version=$1
image=$2
release=$(cd "$3" && pwd)
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$version" \
  -o "$stage" ./server/cmd/hyperspanner-server ./server/cmd/hyperspanner-proxmox
mkdir "$stage/release"
for file in install.sh install-runner.sh hyperspanner-linux-x64.tar.gz hyperspanner-mac-arm64.tar.gz; do
  cp "$release/$file" "$stage/release"
done
cp THIRD_PARTY.md "$stage"
cp "$(go env GOROOT)/LICENSE" "$stage/LICENSE-go.txt"
chmod -R a+rX "$stage" # whatever the umask is, the image's user can read the files

# The label links the package on GitHub to the repo.
docker build --platform linux/amd64 --file server/Dockerfile --tag "$image" \
  --label org.opencontainers.image.source=https://github.com/ainvil/hyperspanner \
  --label "org.opencontainers.image.revision=$version" "$stage"
