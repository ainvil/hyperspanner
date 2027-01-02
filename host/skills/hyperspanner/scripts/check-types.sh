#!/bin/sh
# Checks the types of a plugin: bash check-types.sh <the plugin's folder>
# It fetches TypeScript and the types that a plugin needs from npm into a folder that it deletes again, and changes nothing in the plugin's.
# Its exit code is 1 if it has found errors, and 2 if it could not check.
set -eu
fail() {
  echo "check-types.sh: $*, so nothing was checked" >&2
  exit 2
}
[ -f "${1:-}/plugin.json" ] || fail "no plugin.json in the folder “${1:-}”"
root=$(cd "$(dirname "$0")/../../../.." && pwd -P)
cd "$1"
plugin=$(pwd -P)
if [ -z "$(find . -name node_modules -prune -o \( -name '*.ts' -o -name '*.tsx' \) -print)" ]; then
  echo "The plugin has no TypeScript"
  exit
fi
tools=$(mktemp -d)
trap 'rm -rf "$tools"' EXIT
set -- typescript@7 @types/react@19 @types/node@24
# An extension gets pi's packages from pi itself, so they are not in the plugin's folder.
if grep -rqE --include='*.ts' --exclude-dir=node_modules '"(@earendil-works/|@mariozechner/|typebox|@sinclair/typebox)' .; then
  set -- "$@" @earendil-works/pi-coding-agent typebox
fi
npm install --prefix "$tools" --ignore-scripts --include=optional --no-audit --no-fund --loglevel=error "$@" >&2 ||
  fail "npm could not fetch TypeScript"
# The build gives the text of a style sheet.
echo 'declare module "*.css" { const text: string; export default text; }' >"$tools/modules.d.ts"
cat >"$tools/tsconfig.json" <<END
{
  "compilerOptions": {
    "target": "es2023", "lib": ["es2023", "dom", "dom.iterable"], "module": "esnext", "moduleResolution": "bundler",
    "jsx": "react-jsx", "allowImportingTsExtensions": true, "noEmit": true, "strict": true, "skipLibCheck": true,
    "typeRoots": ["$tools/node_modules/@types"], "types": ["node"],
    "paths": {
      "hyperspanner": ["$root/app/src/renderer/plugins/hyperspanner.ts"],
      "hyperspanner/program": ["$root/runner/internal/runner/program/program.ts"],
      "@mariozechner/*": ["$tools/node_modules/@earendil-works/*"],
      "@sinclair/typebox": ["$tools/node_modules/typebox"],
      "*": ["$tools/node_modules/*", "$tools/node_modules/@types/*"]
    }
  },
  "include": ["$plugin", "$tools/modules.d.ts"],
  "exclude": ["$plugin/node_modules"]
}
END
status=0
"$tools/node_modules/.bin/tsc" --pretty false -p "$tools/tsconfig.json" >"$tools/out" || status=$?
# TypeScript ends with 1 or 2 if it has found errors, which it then prints with their files.
if [ "$status" -gt 2 ] || { [ "$status" != 0 ] && ! grep -q '^[^ ].*([0-9,]*): error' "$tools/out"; } || grep -q 'tsconfig\.json(\|^error ' "$tools/out"; then
  cat "$tools/out" >&2
  fail "TypeScript failed"
fi
# Hyperspanner's own files lack their packages here, so only the errors of the plugin's files count.
# An error can have more lines, which are indented.
awk '/^[^ ]/ { own = !/^(\.\.)?\// } own { print; found = 1 } END { exit found }' "$tools/out" && echo "No errors in the types"
