#!/bin/sh
# Installs or updates Hyperspanner: the app on this Mac, and the runner and the chat host on another machine.
#
#   sh install.sh <machine>
#
# <machine> is what you would give to ssh.
# On another system than a Mac, this installs only the runner and the chat host.
set -eu

VERSION=@VERSION@ # the build fills it in
RELEASE=https://github.com/ainvil/hyperspanner/releases/download/rolling
APP=/Applications/Hyperspanner.app

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

download() {
  curl -fsSL -o "$tmp/$1" "$RELEASE/$1" || fail "could not download $RELEASE/$1.
If a newer version came out just now, run the whole command again."
}

# Runs in the login shell of the other machine, whichever that is, and reads the archive from its input.
# It must not contain a single quote.
unpack='set -eu
[ "$(uname -sm)" = "Linux x86_64" ] || { echo "The runner needs Linux on x86-64, and this machine has $(uname -sm)." >&2; exit 1; }
root=$HOME/.local/share/hyperspanner
mkdir -p "$root"
dir=$(mktemp -d "$root/.new-XXXXXX")
trap "rm -rf \"$dir\"" EXIT
tar -xzf - -C "$dir"
"$dir/hyperspanner-runner" install'

install_runner() {
  echo "Installing the runner and the chat host on $machine"
  # The app connects without a terminal too, so that ssh cannot ask it anything.
  status=0
  ssh -T -o BatchMode=yes -o ConnectTimeout=15 -- "$machine" "sh -c '$unpack'" <"$tmp/$linux" || status=$?
  case $status in
  0) ;;
  255) fail "ssh failed. \"ssh $machine\" has to work without a question." ;;
  *) fail "the installation on $machine failed, for the reason above" ;;
  esac
}

app_runs() {
  pgrep -f "^$APP/Contents/MacOS/Hyperspanner" >/dev/null
}

install_app() {
  echo "Installing the app in $APP"
  tar -xzf "$tmp/$mac" -C "$tmp"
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
  # An app that uses a server goes on with it.
  if ! grep -qs '"server"[[:space:]]*:' "$settings/settings.json"; then
    printf '{"machine": "%s"}\n' "$machine" >"$settings/settings.json"
  fi
  open "$APP"
}

# A function, so that sh runs nothing of a script that was cut off on its way.
main() {
  [ $# -eq 1 ] || fail "name the machine that runs pi, as you would for ssh"
  machine=$1
  case $machine in
  -* | '' | *[!A-Za-z0-9@._:/%-]*) fail "\"$machine\" is not the name of a machine" ;;
  esac
  system=$(uname -s)
  if [ "$system" = Darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" != 1 ]; then
    fail "the app needs a Mac with Apple silicon"
  fi

  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  linux=hyperspanner-$VERSION-linux-x64.tar.gz
  mac=hyperspanner-$VERSION-mac-arm64.tar.gz
  echo "Downloading version $VERSION"
  download "$linux"
  if [ "$system" = Darwin ]; then download "$mac"; fi
  install_runner
  if [ "$system" = Darwin ]; then
    install_app
  else
    echo "The app is only built for Macs, so it is not installed here."
  fi
  echo "Done"
}

main "$@"
