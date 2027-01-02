#!/bin/sh
# Builds install-runner.sh and the archive with the runner and the chat host: build-linux.sh <version> <folder for the results>
set -eu
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=$version" \
  -o "$stage/hyperspanner-runner" ./runner/cmd/hyperspanner-runner

# The host's packages, without those for development.
mkdir "$stage/host" "$stage/app" "$stage/install"
cp package.json package-lock.json "$stage"
cp app/package.json "$stage/app"
cp install/package.json "$stage/install"
cp -R host/package.json host/src host/extension host/skills "$stage/host"
npm ci --prefix "$stage" --workspace @hyperspanner/host --omit=dev --ignore-scripts --no-audit --no-fund
rm -r "$stage/app" "$stage/install" "$stage/package.json" "$stage/package-lock.json" "$stage/node_modules/@hyperspanner"

# What the skill in host/skills points to, at the same paths as in the repo.
for path in app/docs app/src/renderer app/src/shared host/docs runner/docs runner/internal/runner/program server/docs; do
  mkdir -p "$stage/$(dirname "$path")"
  cp -R "$path" "$stage/$path"
done

cp THIRD_PARTY.md "$stage"
cp "$(go env GOROOT)/LICENSE" "$stage/LICENSE-go.txt"

tar -czf "$out/hyperspanner-linux-x64.tar.gz" -C "$stage" .
cp install/install-runner.sh "$out"
