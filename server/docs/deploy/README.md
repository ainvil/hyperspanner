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

Three things hold for every deployment:

- **One server for each database.** Stop the old one before the new one starts.
- **Something in front of the server adds TLS.** It lets WebSockets and requests of 16 MiB through, gives a request five minutes to arrive, and limits the rate of requests to `/login`.
- **The server ends if it cannot reach the database when it starts.** So something has to start it again.

## With Docker Compose

The example [`compose.yaml`](compose.yaml) runs the server, a PostgreSQL, and [Traefik](https://traefik.io), which gets a certificate from Let's Encrypt.
It needs Docker Compose 2.23.1 or newer, and a computer that the internet reaches at the server's name on the ports 80 and 443.

1. Copy `compose.yaml` and [`example.env`](example.env) into a folder, the second one as `.env`.
2. Fill in `.env`. It holds secrets, so let nobody else read it: `chmod 600 .env`.
3. Run `docker compose up --detach`.

To update the server, change `HYPERSPANNER_COMMIT` and run the same command again.

## On Kubernetes

The example [`kubernetes.yaml`](kubernetes.yaml) runs the server behind Traefik.
It does not contain a database, so you need a PostgreSQL, version 13 or newer, that the cluster reaches.

1. Replace the made-up values: the tag of the image, the addresses, and the client.
2. Create the namespace: `kubectl create namespace hyperspanner`.
3. Put the two secrets in a file `secret.env`, one on each line, as in `HYPERSPANNER_DATABASE_URL=postgres://user:password@host/name`.
   The other one is `HYPERSPANNER_OIDC_CLIENT_SECRET`.
4. Create the secret from it: `kubectl create secret generic hyperspanner-server --namespace hyperspanner --from-env-file secret.env`.
5. Put the certificate in the secret `hyperspanner-tls`, or let [cert-manager](https://cert-manager.io) do it.
6. Run `kubectl apply --filename kubernetes.yaml`.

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
