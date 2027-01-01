#!/bin/sh
# Checks an image of the server, and starts the example for Docker Compose with it: image.sh <version> <name of the image> <folder with the release>
# It opens no port on this computer, and cannot reach the internet: it calls the proxy at its address in Docker's network.
set -eu
version=$1
image=$2
release=$(cd "$3" && pwd)
cd "$(dirname "$0")/../docs/deploy"
dir=$(mktemp -d)

cat >"$dir/env" <<END
HYPERSPANNER_COMMIT=unused
HYPERSPANNER_HOST=hyperspanner.example.com
POSTGRES_PASSWORD=$(openssl rand -hex 32)
HYPERSPANNER_OIDC_ISSUER=https://login.example.com
HYPERSPANNER_OIDC_CLIENT_ID=hyperspanner
HYPERSPANNER_OIDC_CLIENT_SECRET=unused
HYPERSPANNER_OIDC_SCOPES=openid
HYPERSPANNER_ALLOWED_SUBS=
END
cat >"$dir/test.yaml" <<END
services:
  server:
    image: $image
    pull_policy: never
  proxy:
    ports: !reset []
networks:
  default:
    internal: true
END

compose() {
  docker compose --project-name "hyperspanner-test-$$" --env-file "$dir/env" --file compose.yaml --file "$dir/test.yaml" "$@"
}
fail() {
  echo "$1" >&2
  compose logs >&2
  exit 1
}
trap 'compose down --volumes; rm -rf "$dir"' EXIT

compose up --detach
server=$(compose ps --all --quiet server)
proxy=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$(compose ps --quiet proxy)")

# The proxy has a certificate of its own here, since it cannot reach Let's Encrypt.
ask() {
  curl --silent --insecure --max-time 20 --resolve "hyperspanner.example.com:443:$proxy" "$@"
}
for _ in $(seq 30); do
  health=$(ask https://hyperspanner.example.com/health) || true
  if [ "$health" = ok ]; then break; fi
  sleep 1
done
[ "$health" = ok ] || fail "The server does not answer its health check: $health"

user=$(docker top "$server" -o uid,pid | awk 'NR == 2 { print $1 }')
[ "$user" = 65532 ] || fail "The server runs as the user $user."
docker logs "$server" 2>&1 | grep -q "version=$version\$" || fail "The server does not have the version $version."
# The program for Proxmox runs, and says what it lacks.
docker exec "$server" /hyperspanner-proxmox </dev/null | grep -q "HYPERSPANNER_PROXMOX_URL is missing" ||
  fail "The image does not have the program for Proxmox."
for file in THIRD_PARTY.md LICENSE-go.txt etc/ssl/certs/ca-certificates.crt; do
  docker cp --quiet "$server:/$file" "$dir/file" || fail "The image does not have $file."
done

# What the installers download, and the installers with the server's address.
for file in hyperspanner-linux-x64.tar.gz hyperspanner-mac-arm64.tar.gz; do
  ask --output "$dir/download" "https://hyperspanner.example.com/release/$file"
  cmp "$dir/download" "$release/$file" || fail "The server does not give out $file."
done
for file in install.sh install-runner.sh; do
  ask --output "$dir/download" "https://hyperspanner.example.com/$file"
  sed 's|@SERVER@|https://hyperspanner.example.com|' "$release/$file" | cmp - "$dir/download" || fail "The server does not give out $file."
done

first=
for _ in $(seq 40); do
  last=$(ask --output /dev/null --write-out '%{http_code}' https://hyperspanner.example.com/login)
  first=${first:-$last}
done
[ "$first $last" = "400 429" ] || fail "The sign-in has no limit: the first request got $first, and the last one $last."

echo "The image works."
