#!/bin/sh
# Installs or updates the runner and the chat host on this machine, from the server that gave out this script.
# If HYPERSPANNER_TOKEN has a machine's token, this machine then joins the server as that one.
# The token is not an argument, since other users of the machine can see those.
set -eu

SERVER='@SERVER@' # the server fills in its own address

fail() {
  echo "install-runner.sh: $*" >&2
  exit 1
}

# A function, so that sh runs nothing of a script that was cut off on its way.
main() {
  token=${HYPERSPANNER_TOKEN:-}
  unset HYPERSPANNER_TOKEN # the programs below do not need it
  [ "$(uname -sm)" = "Linux x86_64" ] || fail "the runner needs Linux on x86-64, and this machine has $(uname -sm)"
  [ -n "$token" ] || [ -e "$HOME/.local/state/hyperspanner/server.json" ] ||
    fail "this machine has not joined a server yet. Take the command for it from the app, under \"Machines and apps\"."

  root=$HOME/.local/share/hyperspanner
  mkdir -p "$root"
  dir=$(mktemp -d "$root/.new-XXXXXX")
  trap 'rm -rf "$dir"' EXIT
  echo "Downloading the runner and the chat host from $SERVER"
  curl -fsS -o "$dir/archive" "$SERVER/release/hyperspanner-linux-x64.tar.gz" || fail "the download failed"
  tar -xzf "$dir/archive" -C "$dir"
  rm "$dir/archive"
  "$dir/hyperspanner-runner" install
  if [ -n "$token" ]; then
    printf '%s\n' "$token" | "$HOME/.local/bin/hyperspanner-runner" join "$SERVER"
  fi
  echo "Done"
}

main "$@"
