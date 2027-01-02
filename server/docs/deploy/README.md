# Deploy the server

The server is published as a container image, `ghcr.io/ainvil/hyperspanner-server`, for Linux on x86-64.
Each commit on `main` that passes CI has a tag, the first 12 characters of its hash.
The [list of the tags](https://github.com/ainvil/hyperspanner/pkgs/container/hyperspanner-server) is on GitHub.
The tag `rolling` is the newest one.
Name a commit in a deployment, so that you decide when the server is updated.

The program runs as the user 65532, listens on port 8080, and writes its log to the standard output.
The [README](../../../README.md#run-the-server-from-the-source) lists the variables that configure it, and says how to set up the login provider and how to learn your `sub`.

The image holds the whole release, so it also gives out the app, the runner and the chat host of its commit, as the [README](../../../README.md#install-and-update) says.
It takes about 200 MB on the disk.
The server reads those files from the image each time, and does not need more memory for them.

Each machine installs the runner that its server gives out, after every update of the server.
So whoever controls the server or its image can run programs on all of your machines.

The image also has a program with which the server creates [machines on Proxmox VE](proxmox.md), if you set that up.

The server parts of plugins run in a second container, [the plugin host](#the-plugin-host), from the image `ghcr.io/ainvil/hyperspanner-plugins` of the same commit.
Without it, the server works as before, and the app says that server parts cannot run.

Three things hold for every deployment:

- **One server for each database.** Stop the old one before the new one starts.
- **Something in front of the server adds TLS.** It lets WebSockets and requests of 64 MiB through, gives a request five minutes to arrive, and limits the rate of requests to `/login`.
- **The server ends if it cannot reach the database when it starts.** So something has to start it again.

## With Docker Compose

The example [`compose.yaml`](compose.yaml) runs the server, a PostgreSQL, and [Traefik](https://traefik.io), which gets a certificate from Let's Encrypt.
It needs Docker Compose 2.23.1 or newer, and a computer that the internet reaches at the server's name on the ports 80 and 443.

1. Copy `compose.yaml` and [`example.env`](example.env) into a folder, the second one as `.env`.
2. Fill in `.env`. It holds secrets, so let nobody else read it: `chmod 600 .env`.
3. Run `docker compose up --detach`.

To update the server, change `HYPERSPANNER_COMMIT` and run the same command again.

Docker keeps at most 50 MB of logs for each service, and then deletes the oldest ones.
Without this limit, requests from strangers could fill the disk, which the database needs too.

If you have copied an older version of the example, take over:

- the service `plugins`, its network and its volume, and the `networks` of the service `proxy`
- `x-logging`, and the line `logging` of each service

## On Kubernetes

The example [`kubernetes.yaml`](kubernetes.yaml) runs the server behind Traefik.
It does not contain a database, so you need a PostgreSQL, version 13 or newer, that the cluster reaches.

1. Replace the made-up values: the tag of the image, the addresses, and the client. If you do not want [web addresses](#web-addresses), leave out their variable and their ingress.
2. Create the namespace: `kubectl create namespace hyperspanner`.
3. Put the two secrets in a file `secret.env`, one on each line, as in `HYPERSPANNER_DATABASE_URL=postgres://user:password@host/name`.
   The other one is `HYPERSPANNER_OIDC_CLIENT_SECRET`.
4. Create the secret from it: `kubectl create secret generic hyperspanner-server --namespace hyperspanner --from-env-file secret.env`.
5. Put the certificate in the secret `hyperspanner-tls`, or let [cert-manager](https://cert-manager.io) do it.
6. Run `kubectl apply --filename kubernetes.yaml`.

To update the server:

1. Make a dump of the database. An update can change the tables, and an older server does not start with the tables of a newer one.
2. In `kubernetes.yaml`, set the tag of both images, `hyperspanner-server` and `hyperspanner-plugins`, to the same new commit.
3. Run `kubectl apply --filename kubernetes.yaml`.
4. Run `kubectl rollout status deployment hyperspanner-server --namespace hyperspanner`, which waits until the new server answers.
   If it does not, `kubectl logs deployment/hyperspanner-server --namespace hyperspanner` shows why.

Kubernetes stops the old server before it starts the new one, so the server is away for a moment.
The sessions on your machines go on meanwhile.

Kubernetes limits the logs of each container itself, to 50 MiB unless the cluster has another setting.

The example also has the plugin host, with a volume for its key.

The server builds plugins in the folder `/tmp`, which has to be writable.
The example mounts an `emptyDir` there, since the rest of the container's files are read-only.
Add it if you have copied an older version of the example.

For plugins with packages, the server has to reach the npm registry.
The server unpacks a person's Git repo in its memory, so leave it at least 1 GiB if you set a limit.

Traefik gives a request 60 seconds to arrive.
A machine with a slow connection can need longer to send a large plugin or push, so raise the limit in the configuration of Traefik itself: `--entrypoints.websecure.transport.respondingtimeouts.readtimeout=5m`.

With another ingress than Traefik, replace the `Middleware` and the annotations.
Some ingresses refuse a request of 64 MiB unless a setting allows it, such as `nginx.ingress.kubernetes.io/proxy-body-size: 65m` for ingress-nginx.
Some also end a WebSocket that is quiet for a while, but the server sends a ping every five seconds.

## Web addresses

With a second domain, you open the web servers on your machines in a browser, at addresses such as `https://5173--dev-box.apps.example.net`.
Only the person who owns a machine can open its addresses, as the [protocol](../protocol.md#web-addresses) says.

Register a domain only for this, such as `example.net` if the server is at `hyperspanner.example.com`.
A page at a web address shares cookies with everything below the same registered domain.
With web addresses below `example.com`, a page on a machine could set cookies for your other services there, such as the login provider.
The web server on the machine would also get each cookie that one of them sets for all of `example.com`.
The web addresses share cookies with each other too, so do not put anything else below the new domain.

Choose a name below it, such as `apps.example.net`, and point all names below that one to the same place as the server, with a DNS entry for `*.apps.example.net`.
The server refuses a domain that contains its own address, such as `example.com` here.
The domain needs a certificate for `*.apps.example.net`, which Let's Encrypt only gives to someone who can change the domain's DNS.

- **With Docker Compose,** Traefik changes the DNS itself:
  1. In `.env`, take away the `#` before `HYPERSPANNER_WEB_DOMAIN` and `HYPERSPANNER_DNS_PROVIDER`.
     The second one is the name of your DNS provider in the [list of Traefik](https://doc.traefik.io/traefik/https/acme/#providers).
  2. Put the variables that the list names for this provider into a file `dns.env` beside `compose.yaml`, and let nobody else read it: `chmod 600 dns.env`.
  3. In `compose.yaml`, take away the `#` before the two lines with `dnschallenge`, before `env_file`, and before the route `web`.
  4. Run `docker compose up --detach`.
- **On Kubernetes,** the example has an ingress of its own for the second domain.
  Put the certificate in the secret `hyperspanner-web-tls`, or let cert-manager do it with a DNS challenge.
  If you do not want web addresses, leave out the variable `HYPERSPANNER_WEB_URL` and this ingress.

The server has no limit for the time that an upload to a web server takes, but Traefik has one for every request: 60 seconds, or five minutes in the example for Docker Compose.
To upload for longer, raise its `readtimeout`.

## Your own certificate authority

If you have a certificate authority of your own, the server has to know it before it can reach a service with a certificate from it.
This holds for the login provider, a [remote](#a-remote-for-the-repo) and an npm registry.
The API of Proxmox has [a setting of its own](proxmox.md#settings) instead.

Put the authority's certificate into a file `own-ca.pem`, in the PEM format.
The server then accepts it in addition to the authorities that it already knows.

- **With Docker Compose,** put the file beside `compose.yaml`, and let the server's user read it: `chmod 644 own-ca.pem`.
  In `compose.yaml`, take away the `#` before `volumes` of the service `server` and before the line with `own-ca.pem`.
  Then run `docker compose up --detach`.
- **On Kubernetes,** run `kubectl create configmap hyperspanner-own-ca --namespace hyperspanner --from-file own-ca.pem`.
  In `kubernetes.yaml`, take away the `#` before the two places that name `own-ca`, and apply the file again.

If the certificate changes later, replace the file or the config map, and restart the server: `docker compose restart server`, or `kubectl rollout restart deployment hyperspanner-server --namespace hyperspanner`.

The server parts of plugins run in Node, which has a list of its own.
If one of them has to reach such a service, mount the file in the plugin host too, and set the variable `NODE_EXTRA_CA_CERTS` there to its path.

**The server's own address needs a certificate that every system accepts,** such as one from Let's Encrypt.
The app does not use the authorities that you have added to your Mac, so it cannot connect to a server with a certificate from your own one.
Let's Encrypt also gives a certificate to a server that the internet does not reach, if you prove with a DNS entry that the domain is yours.

## If the login provider gets a new address

The server knows a person by the address of the login provider, `HYPERSPANNER_OIDC_ISSUER`, together with their `sub`.
With only a new address in the settings, everybody is a new person to the server.
It then refuses the apps, the machines and the plugin host that you had, and whoever signs in again finds no machines, projects or plugins.
Nothing is deleted, so you can also do the following afterwards:

1. Stop the server: `docker compose stop server`, or `kubectl scale deployment hyperspanner-server --namespace hyperspanner --replicas 0`.
2. Make a dump of the database.
3. Set `HYPERSPANNER_OIDC_ISSUER` to the new address, exactly as the provider writes it.
4. Run this in the database, with your two addresses. With Docker Compose, `docker compose exec database psql --username hyperspanner` opens it.

   <!-- A test runs these. -->

   ```sql
   BEGIN;
   -- Whoever has signed in since the change is there twice. This puts the new one aside.
   UPDATE people SET issuer = 'unused ' || now() WHERE issuer = 'https://new-login.example.com'
     AND sub IN (SELECT sub FROM people WHERE issuer = 'https://login.example.com');
   UPDATE people SET issuer = 'https://new-login.example.com' WHERE issuer = 'https://login.example.com';
   COMMIT;
   ```

5. Start the server: `docker compose up --detach`, or `kubectl apply --filename kubernetes.yaml`.

The apps, the machines and the plugin host then connect again by themselves.

The steps only work if the provider still has the same `sub` for each person, which the page after a refused sign-in shows.
If yours has changed, as with another program as the provider, set the new one in `HYPERSPANNER_ALLOWED_SUBS`.
Also run `UPDATE people SET sub = '<new>' WHERE sub = '<old>';` in the database, before the commands of step 4.

## A signed identity

With a private key of its own, the server can sign tokens with which your machines and plugins log in to OpenBao or Vault, as [identity.md](../identity.md) says.
Make the key as the first step there says, into the file `identity.pem`.

- **With Docker Compose,** put the file beside `compose.yaml`, and let only the server's user read it: `sudo chown 65532 identity.pem && sudo chmod 400 identity.pem`.
  In `.env`, take away the `#` before `HYPERSPANNER_IDENTITY_KEY_FILE`, and in `compose.yaml` the ones before `volumes` and the line with `identity.pem`.
  Then run `docker compose up --detach`.
- **On Kubernetes,** run `kubectl create secret generic hyperspanner-identity --namespace hyperspanner --from-file identity.pem`.
  In `kubernetes.yaml`, take away the `#` before the three places that name the identity, and apply the file again.

## A remote for the repo

Each person can have the server push their Git repo to another place, such as a private repo on GitHub, and get what others push there as a request.
They set the address in the app, and the server needs a login for it, from a file `logins.json`:

```json
[{ "sub": "<your sub>", "address": "https://github.com", "user": "<your name there>", "password": "<token>" }]
```

Use a token that can read and write this one repo only. On GitHub, this is a fine-grained token with the permission “Contents: Read and write”.

- **With Docker Compose,** put the file beside `compose.yaml`, and let only the server's user read it: `sudo chown 65532 logins.json && sudo chmod 400 logins.json`.
  In `.env`, take away the `#` before `HYPERSPANNER_REMOTE_LOGINS_FILE`, and in `compose.yaml` the ones before `volumes` and the line with `logins.json`.
  Then run `docker compose up --detach`.
- **On Kubernetes,** run `kubectl create secret generic hyperspanner-logins --namespace hyperspanner --from-file logins.json`.
  In `kubernetes.yaml`, take away the `#` before the three places that name the logins, and apply the file again.

Then set the address in the app, in the panel “Plugins”.

## The plugin host

The plugin host runs the server parts of your plugins, which are programs that you or your agents have written.
So it is a container of its own, which can reach neither the database nor the server's own port.

To let it join:

1. Open the page “Plugin host” of your server, at `/plugin-host`, and get a token. It works once, and for an hour.
2. Give it to the plugin host:
   - With Docker Compose, set `HYPERSPANNER_PLUGIN_HOST_TOKEN` in `.env`, and run `docker compose up --detach`.
   - On Kubernetes, run `kubectl create secret generic hyperspanner-plugins --namespace hyperspanner --from-literal token=<token>`, and then `kubectl rollout restart deployment hyperspanner-plugins --namespace hyperspanner`.
3. Load the page again. It says “Connected”.

The plugin host keeps its key in the volume at `/state`, so a new container does not need another token.
It belongs to the person who got the token. A server with several people needs one plugin host for each.

**What the server parts can reach:**

- **Each variable of the container,** apart from the token. To give a server part a secret, add one below `environment` of the service `plugins` in `compose.yaml`, or below `env` of the deployment `hyperspanner-plugins`, but know that all server parts can read it. They can also read the key of the plugin host, which opens the server parts themselves, their [identity](../identity.md#what-an-identity-is-worth), and what each of them keeps in its store on the server.
- **The internet,** and in Docker Compose also your own network, as every container can. Use the firewall of the computer if they should not.
- **In Kubernetes, no private address,** apart from the ingress and the cluster's DNS, as the `NetworkPolicy` in the example says.
  Change these parts of it if your cluster differs:
  - The example does not know your database. If that has a public address, add it under `except`.
  - The ingress has to be Traefik with its usual label. For another one, replace the label.
  - If your server's public name leads to a private address, allow that address.

A `NetworkPolicy` does nothing in a cluster whose network plugin does not enforce it, such as Flannel alone.
To check yours, run this with the address of your database, which has to print `no`:

```sh
kubectl exec --namespace hyperspanner deployment/hyperspanner-plugins -- /nodejs/bin/node -e '
  const s = require("net").connect({ host: process.argv[1], port: 5432, timeout: 5000 });
  const end = (text) => { console.log(text); process.exit(); };
  s.on("connect", () => end("yes")).on("timeout", () => end("no")).on("error", () => end("no"));
' <address of the database>
```

**Memory:** the plugin host ends a server part that has more than 256 MiB, with the programs that it has started.
It looks four times a second, so the container has a limit too, of 1 GiB in the examples.
If you have many server parts, raise it.
