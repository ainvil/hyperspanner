#!/bin/sh
# Builds the archive with the app, on a Mac: build-mac.sh <version> <folder for the results>
set -eu
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

npm run build --workspace @hyperspanner/app
# Vite has put the app's packages into its files, so the app needs no node_modules.
mkdir "$stage/app"
cp -R app/package.json app/out "$stage/app"
npx electron-packager "$stage/app" Hyperspanner --platform=darwin --arch=arm64 --asar --no-prune \
  --electron-version="$(node -p 'require("electron/package.json").version')" \
  --app-bundle-id=io.github.ainvil.hyperspanner --build-version="$version" --out="$stage"
built=$stage/Hyperspanner-darwin-arm64
# Apple silicon runs only signed programs. "-" signs without an identity.
codesign --force --deep --sign - "$built/Hyperspanner.app"
codesign --verify --deep --strict "$built/Hyperspanner.app"

cp THIRD_PARTY.md "$built"
COPYFILE_DISABLE=1 tar -czf "$out/hyperspanner-$version-mac-arm64.tar.gz" -C "$built" .
