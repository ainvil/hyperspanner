#!/bin/sh
# Checks the images of the server and the plugin host, and starts the example for Docker Compose with them:
# image.sh <version> <the server's image> <the plugin host's image> <folder with the release>
# It opens no port on this computer, and cannot reach the internet: it calls the proxy at its address in Docker's network.
set -eu
version=$1
image=$2
plugins_image=$3
release=$(cd "$4" && pwd)
cd "$(dirname "$0")/../docs/deploy"
dir=$(mktemp -d)

# The domain of the web addresses is not below the registered domain of the server, with which it would share cookies.
registered() { sed -e 's|^https://||' -e 's/.*\.\([^.]*\.[^.]*\)$/\1/'; }
value() { sed -n "s/^[# ]*$1=//p" example.env; }
of_kubernetes() { sed -n "/name: $1\$/{n;s/.*value: //p;}" kubernetes.yaml | head -n 1; }
for pair in "$(value HYPERSPANNER_HOST) $(value HYPERSPANNER_WEB_DOMAIN)" "$(of_kubernetes HYPERSPANNER_PUBLIC_URL) $(of_kubernetes HYPERSPANNER_WEB_URL)"; do
  own=$(echo "${pair% *}" | registered)
  web=$(echo "${pair#* }" | registered)
  if [ -z "$own" ] || [ -z "$web" ] || [ "$own" = "$web" ]; then
    echo "The examples have the web addresses below $web, and the server below $own." >&2
    exit 1
  fi
done

cat >"$dir/env" <<END
HYPERSPANNER_COMMIT=unused
HYPERSPANNER_HOST=hyperspanner.example.com
POSTGRES_PASSWORD=$(openssl rand -hex 32)
HYPERSPANNER_OIDC_ISSUER=https://login.example.com
HYPERSPANNER_OIDC_CLIENT_ID=hyperspanner
HYPERSPANNER_OIDC_CLIENT_SECRET=unused
HYPERSPANNER_OIDC_SCOPES=openid
HYPERSPANNER_ALLOWED_SUBS=ada
HYPERSPANNER_WEB_DOMAIN=apps.example.net
END
# The proxy has a certificate of its own here, since it cannot reach Let's Encrypt. It also stands in for the login provider.
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=hyperspanner.example.com \
  -addext 'subjectAltName=DNS:hyperspanner.example.com,DNS:login.example.com,DNS:*.apps.example.net' -keyout "$dir/key.pem" -out "$dir/certificate.pem" 2>/dev/null
chmod 644 "$dir/certificate.pem"
# The server knows the certificate by the line of the example for an authority of one's own, which a person has to turn on.
cp "$dir/certificate.pem" "$dir/own-ca.pem"
chmod 644 "$dir/own-ca.pem" # whatever the umask is
sed -e '/^    # volumes:$/s/# //' -e '/# .*own-ca\.pem/s/# //' compose.yaml >"$dir/compose.yaml"
cat >"$dir/test.yaml" <<END
services:
  server:
    image: $image
    pull_policy: never
  plugins:
    image: $plugins_image
    pull_policy: never
    environment:
      NODE_EXTRA_CA_CERTS: /etc/ssl/certs/own-ca.pem # also for the server part of the plugin below
    volumes:
      - $dir/own-ca.pem:/etc/ssl/certs/own-ca.pem:ro
  proxy:
    ports: !reset []
    networks:
      default:
        aliases: [login.example.com]
    volumes:
      - $dir/certificate.pem:/certificate.pem:ro
      - $dir/key.pem:/key.pem:ro
    configs:
      - source: routes-of-test
        target: /routes.yaml
networks:
  default:
    internal: true
  plugins:
    internal: true
configs:
  routes-of-test:
    file: $dir/routes.yaml
END

compose() {
  docker compose --project-name "hyperspanner-test-$$" --env-file "$dir/env" --file "$dir/compose.yaml" --file "$dir/test.yaml" "$@"
}
fail() {
  echo "$1" >&2
  compose logs >&2
  exit 1
}
trap 'compose down --volumes; rm -rf "$dir"' EXIT

# The example's own routes, also the one that a person has to turn on, with the certificate. Docker writes each $ in them as $$.
touch "$dir/routes.yaml"
docker compose --env-file "$dir/env" --file compose.yaml config --format json | python3 -c 'import json, sys; print(json.load(sys.stdin)["configs"]["routes"]["content"])' |
  sed -e '/# web:/,/service: server/s/# //' -e 's/[$][$]/$/g' >"$dir/routes"
cat "$dir/routes" - >"$dir/routes.yaml" <<END
tls:
  stores:
    default:
      defaultCertificate: {certFile: /certificate.pem, keyFile: /key.pem}
END

compose up --detach
server=$(compose ps --all --quiet server)
# The address of a service in one of the two networks.
address() {
  docker inspect --format "{{(index .NetworkSettings.Networks \"hyperspanner-test-$$_$2\").IPAddress}}" "$(compose ps --quiet "$1")"
}
proxy=$(address proxy default)

ask() {
  curl --silent --cacert "$dir/certificate.pem" --max-time 20 --resolve "hyperspanner.example.com:443:$proxy" "$@"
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

for service in $(compose config --services); do
  limit=$(docker inspect --format '{{index .HostConfig.LogConfig.Config "max-size"}} {{index .HostConfig.LogConfig.Config "max-file"}}' "$(compose ps --all --quiet "$service")")
  [ "$limit" = "10m 5" ] || fail "The logs of the service $service have another limit: $limit"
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

# The address of a web server on a machine leads to the sign-in.
web=$(ask --resolve "5173--box.apps.example.net:443:$proxy" --header "Accept: text/html" --output /dev/null --write-out '%{http_code} %{redirect_url}' https://5173--box.apps.example.net/)
case $web in
  "303 https://hyperspanner.example.com/login/web?"*) ;;
  *) fail "A web address answers $web." ;;
esac

# The server asks the login provider over TLS, and accepts its certificate. The proxy then has no page there.
challenge=$(printf x | openssl dgst -sha256 -binary | basenc --base64url | tr -d =)
ask --output /dev/null "https://hyperspanner.example.com/login?name=Mac&code_challenge=$challenge"
compose logs server | grep "login provider" | grep -q 404 || fail "The server does not reach a login provider with a certificate of one's own."

first=
for _ in $(seq 40); do
  last=$(ask --output /dev/null --write-out '%{http_code}' https://hyperspanner.example.com/login)
  first=${first:-$last}
done
[ "$first $last" = "400 429" ] || fail "The sign-in has no limit: the first request got $first, and the last one $last."

# The plugin host, with a plugin whose server part tries to connect to each of these addresses.
sql() {
  compose exec -T database psql --username hyperspanner --quiet --tuples-only --no-align --set ON_ERROR_STOP=1
}
wait_for() { # <what> <command…>
  what=$1
  shift
  for _ in $(seq 30); do
    if "$@" >/dev/null 2>&1; then return; fi
    sleep 1
  done
  fail "Not within 30 seconds: $what"
}
says() { compose logs plugins | grep -q "$1"; }
wait_for "the plugin host says that it needs a token" says "waits for a token"

database=$(address database default)
inner=$(address server default)
targets="hyperspanner.example.com:443 database:5432 $database:5432 server:8080 $inner:8080 $proxy:443"
# The addresses are right, since the proxy reaches them from its other network.
for target in "$database 5432" "$inner 8080"; do
  # shellcheck disable=SC2086
  compose exec -T proxy nc -z -w 3 $target || fail "The proxy does not reach $target."
done
code=$(
  cat <<END
import { appendFileSync } from "node:fs";
import { connect } from "node:net";
export default () => {
  appendFileSync("/state/starts", "started\\n");
  for (const target of "$targets".split(" ")) {
    const [host, port] = target.split(":");
    const note = (result) => { appendFileSync("/state/reached", target + " " + result + "\\n"); socket.destroy(); };
    const socket = connect({ host, port: Number(port), timeout: 5000 });
    socket.on("connect", () => note("yes")).on("timeout", () => note("no")).on("error", () => note("no"));
  }
  fetch("https://hyperspanner.example.com/health").then((r) => r.text(), String).then((text) => appendFileSync("/state/health", text));
  setInterval(() => {}, 1000);
};
END
)
token=$(openssl rand -hex 32)
sql <<END
INSERT INTO people (issuer, sub) VALUES ('https://login.example.com', 'ada');
INSERT INTO plugin_hosts (owner, token_hash, token_expires) SELECT id, sha256('$token'), now() + interval '1 hour' FROM people;
INSERT INTO plugins (owner, id, name, api, changed, server_hash, server_code, server_yes)
  SELECT id, 'test', 'Test', 2, now(), '0123456789abcdef', convert_to(\$code\$$code\$code\$, 'UTF8'), 'build' FROM people;
END

# A push of almost 64 MiB, the largest request that the server takes, gets through the proxy.
key=$(openssl rand -hex 32)
echo "INSERT INTO machines (owner, name, key_hash) SELECT id, 'Box', sha256('$key') FROM people" | sql
git init --quiet "$dir/repo"
head -c 66000000 /dev/urandom >"$dir/repo/large"
git -C "$dir/repo" add large
git -C "$dir/repo" -c user.name=Ada -c user.email=ada@example.com -c commit.gpgsign=false commit --quiet --message Large
git -C "$dir/repo" -c http.sslCAInfo="$dir/certificate.pem" -c http.curloptResolve="hyperspanner.example.com:443:$proxy" \
  push --quiet "https://machine:$key@hyperspanner.example.com/repo.git" HEAD:refs/heads/large || fail "The server does not take a large push."

echo "HYPERSPANNER_PLUGIN_HOST_TOKEN=$token" >>"$dir/env"
compose up --detach plugins
runs() { [ "$(compose logs plugins | grep -c "the plugin .* runs")" = "$1" ]; }
wait_for "the plugin host runs the plugin" runs 1

state() { docker cp --quiet "$(compose ps --quiet plugins):/state/$1" "$dir/$1"; }
all_tried() { state reached && [ "$(wc -l <"$dir/reached")" = 6 ]; }
wait_for "the plugin has tried all addresses" all_tried
[ "$(grep " yes" "$dir/reached")" = "hyperspanner.example.com:443 yes" ] ||
  fail "The plugin host reaches other addresses than the server's public one: $(cat "$dir/reached")"

has_health() { state health && [ "$(cat "$dir/health")" = ok ]; }
wait_for "a server part accepts a certificate of one's own" has_health

plugins=$(compose ps --quiet plugins)
user=$(docker top "$plugins" -o uid,pid | awk 'NR > 1 { print $1 }' | sort -u)
[ "$user" = 65532 ] || fail "The plugin host runs as the user $user."
for file in THIRD_PARTY.md LICENSE-go.txt; do
  docker cp --quiet "$plugins:/$file" "$dir/file" || fail "The plugin host's image does not have $file."
done

# A new container has the key of the one before, and needs no token.
sed -i '/^HYPERSPANNER_PLUGIN_HOST_TOKEN=/d' "$dir/env"
compose up --detach --force-recreate plugins
wait_for "a new container of the plugin host runs the plugin" runs 1
[ "$(compose ps --quiet plugins)" != "$plugins" ] || fail "The plugin host has no new container."
state starts
[ "$(wc -l <"$dir/starts")" = 2 ] || fail "The plugin has started $(wc -l <"$dir/starts") times."

echo "The images work."
