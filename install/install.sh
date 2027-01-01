#!/bin/sh
# Installs or updates the app on this Mac, from the server that gave out this script.
set -eu

SERVER='@SERVER@' # the server fills in its own address
APP=/Applications/Hyperspanner.app

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

app_runs() {
  pgrep -f "^$APP/Contents/MacOS/Hyperspanner" >/dev/null
}

# A function, so that sh runs nothing of a script that was cut off on its way.
main() {
  [ "$(uname -s)" = Darwin ] || fail "the app is only built for Macs. To add this machine, take the command from the app."
  [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ] || fail "the app needs a Mac with Apple silicon"

  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  echo "Downloading the app from $SERVER"
  curl -f --progress-bar -o "$tmp/app.tar.gz" "$SERVER/release/hyperspanner-mac-arm64.tar.gz" || fail "the download failed"
  tar -xzf "$tmp/app.tar.gz" -C "$tmp"

  echo "Installing the app in $APP"
  if app_runs; then
    pkill -f "^$APP/Contents/MacOS/Hyperspanner" || true
    tries=0
    while app_runs; do
      tries=$((tries + 1))
      [ $tries -le 50 ] || fail "the app does not quit. Quit it, then run this again."
      sleep 0.2
    done
  fi
  if [ -e "$APP" ]; then
    mv "$APP" "$tmp/old.app" || fail "could not replace $APP.
If macOS says that it kept your terminal from changing apps, allow that in System Settings, under Privacy & Security, App Management."
  fi
  mv "$tmp/Hyperspanner.app" "$APP"

  settings="$HOME/Library/Application Support/Hyperspanner"
  mkdir -p "$settings"
  printf '{"server": "%s"}\n' "$SERVER" >"$settings/settings.json"
  open "$APP"
  echo "Done"
}

main "$@"
