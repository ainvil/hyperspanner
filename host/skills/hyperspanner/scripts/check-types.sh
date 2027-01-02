#!/bin/sh
# Checks the types of a plugin: bash check-types.sh <the plugin's folder>
# It fetches TypeScript and the types of React and Node from npm into a folder that it deletes again, and changes nothing in the plugin's.
set -eu
[ -f "${1:-}/plugin.json" ] || { echo "usage: check-types.sh <folder with a plugin.json>" >&2; exit 2; }
root=$(cd "$(dirname "$0")/../../../.." && pwd -P)
cd "$1"
tools=$(mktemp -d)
trap 'rm -rf "$tools"' EXIT
npm install --prefix "$tools" --ignore-scripts --no-audit --no-fund --loglevel=error typescript@7 @types/react@19 @types/node@24 >&2 ||
  { echo "check-types.sh: npm could not fetch TypeScript, so nothing was checked" >&2; exit 2; }
cat >"$tools/tsconfig.json" <<END
{
  "compilerOptions": {
    "target": "es2023", "lib": ["es2023", "dom", "dom.iterable"], "module": "esnext", "moduleResolution": "bundler",
    "jsx": "react-jsx", "allowImportingTsExtensions": true, "noEmit": true, "strict": true, "skipLibCheck": true,
    "typeRoots": ["$tools/node_modules/@types"], "types": ["node"],
    "paths": {
      "hyperspanner": ["$root/app/src/renderer/plugins/hyperspanner.ts"],
      "hyperspanner/program": ["$root/runner/internal/runner/program/program.ts"],
      "*": ["$tools/node_modules/*", "$tools/node_modules/@types/*"]
    }
  },
  "include": ["$(pwd -P)"],
  "exclude": ["$(pwd -P)/node_modules"]
}
END
# Hyperspanner's own files lack their packages here, so only the errors of the plugin's files count.
# An error can have more lines, which are indented.
"$tools/node_modules/.bin/tsc" --pretty false -p "$tools/tsconfig.json" >"$tools/out" || true
awk '/^[^ ]/ { own = !/^(\.\.)?\// } own { print; found = 1 } END { exit found }' "$tools/out" && echo "No errors in the types"
