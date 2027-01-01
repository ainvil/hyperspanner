#!/bin/sh
# Builds the container image of the server: build-image.sh <version> <name of the image>
set -eu
version=$1
image=$2
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$version" \
  -o "$stage/hyperspanner-server" ./server/cmd/hyperspanner-server
cp THIRD_PARTY.md "$stage"
cp "$(go env GOROOT)/LICENSE" "$stage/LICENSE-go.txt"
chmod -R a+rX "$stage" # whatever the umask is, the image's user can read the files

# The label links the package on GitHub to the repo.
docker build --platform linux/amd64 --file server/Dockerfile --tag "$image" \
  --label org.opencontainers.image.source=https://github.com/ainvil/hyperspanner \
  --label "org.opencontainers.image.revision=$version" "$stage"
