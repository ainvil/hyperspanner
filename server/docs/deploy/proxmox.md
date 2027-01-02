# Machines on Proxmox VE

The server's image has a program, `/hyperspanner-proxmox`, that creates, starts, stops and deletes machines on Proxmox VE 9.
It is the [backend](../backend.md) for Proxmox.
The server calls it if you [set it up](#set-up-the-server).

The program, the script and the permissions below have been tried on a cluster with Proxmox VE 9.2 and shared storage, and on a fresh Proxmox VE 9.3.1 in a container.

A new machine is a full copy of a template.
The new machine runs Ubuntu with Docker, Node, Git, `gh`, pi, OpenSSH's server and the guest agent, and its user `ubuntu` can use `sudo` without a password.
It gets its network address by DHCP, and it has to reach the server.
Its disk has at least 16 GiB, as the template's has.

## Set up Proxmox

Run these commands as root on the Proxmox host.
The values are examples: the template's number `9000`, the storage `local-lvm`, the bridge `vmbr0` and the pool `hyperspanner`.

1. Build the template.
   Take the script from the commit that your server runs, in place of `main`.
   The script downloads Ubuntu, installs the programs on a new machine, and turns that machine into the template.
   This takes some minutes.

   ```sh
   curl -fsSLO https://raw.githubusercontent.com/ainvil/hyperspanner/main/install/proxmox-template.sh
   sh proxmox-template.sh 9000 local-lvm vmbr0
   ```

2. Make a pool for the machines. Do not put the template in it, since the program can delete what is in the pool.

   ```sh
   pveum pool add hyperspanner
   ```

3. Make a user with the permissions that the program needs, and no more.

   ```sh
   pveum role add HyperspannerMachines --privs "Pool.Audit VM.Allocate VM.Audit VM.Config.CPU VM.Config.Disk VM.Config.Memory VM.GuestAgent.FileWrite VM.PowerMgmt"
   pveum role add HyperspannerTemplate --privs "VM.Clone"
   pveum role add HyperspannerStorage --privs "Datastore.AllocateSpace"
   pveum role add HyperspannerNetwork --privs "SDN.Use"
   pveum user add hyperspanner@pve
   pveum acl modify /pool/hyperspanner --users hyperspanner@pve --roles HyperspannerMachines
   pveum acl modify /vms/9000 --users hyperspanner@pve --roles HyperspannerTemplate
   pveum acl modify /storage/local-lvm --users hyperspanner@pve --roles HyperspannerStorage
   pveum acl modify /sdn/zones/localnetwork/vmbr0 --users hyperspanner@pve --roles HyperspannerNetwork
   ```

4. Make a token for that user. The command shows its secret only once.

   ```sh
   pveum user token add hyperspanner@pve server --privsep 0
   ```

A new template changes only new machines.
To replace the template:

1. Build a template with another number.
2. Give the user the role `HyperspannerTemplate` on the new template.
3. Set `HYPERSPANNER_PROXMOX_TEMPLATE` to the new number.

## What each permission is for

| Permission                                            | On           | For                                                   |
| ----------------------------------------------------- | ------------ | ----------------------------------------------------- |
| `VM.Clone`                                            | the template | Copying it                                            |
| `Datastore.AllocateSpace`                             | the storage  | The disk of a new machine, and making it larger       |
| `SDN.Use`                                             | the bridge   | The network card of a new machine                     |
| `VM.Allocate`                                         | the pool     | Making a machine in the pool, and deleting it         |
| `Pool.Audit`, `VM.Audit`                              | the pool     | Seeing what is in the pool, and finding the machines  |
| `VM.Config.CPU`, `VM.Config.Memory`, `VM.Config.Disk` | the pool     | Setting the size                                      |
| `VM.PowerMgmt`                                        | the pool     | Starting and stopping                                 |
| `VM.GuestAgent.FileWrite`                             | the pool     | Giving a new machine the server's address and a token |

## What a machine can reach

A machine is in the network of its bridge, as any other computer there.
Its programs and agents reach everything in that network, such as the Proxmox host, your router and the other computers.
Everything there can also connect to the machine.
Limit this before you let agents work on machines in a network with anything else in it.

**With a network of its own:** if your router or switch separates networks, such as with VLANs, make a bridge for a network that holds only these machines.
Use it in place of `vmbr0` in the steps above, and have the router let the machines reach only the internet and the server.

**With the firewall of Proxmox:** the rules of the template hold for each new machine, since Proxmox copies them with it.

1. Turn on the firewall for the template's network card:

   ```sh
   qm set 9000 --net0 virtio,bridge=vmbr0,firewall=1
   ```

2. Write the rules into the file `/etc/pve/firewall/9000.fw`, with the addresses of your network.
   The first rule that fits decides.

   ```
   [OPTIONS]
   enable: 1

   [RULES]
   OUT ACCEPT -dest 192.168.1.10 -p tcp -dport 443 # the server, if its name leads to a private address
   OUT ACCEPT -dest 192.168.1.1 -p udp -dport 53 # the DNS server
   OUT ACCEPT -dest 192.168.1.1 -p tcp -dport 53
   OUT DROP -dest 10.0.0.0/8,100.64.0.0/10,169.254.0.0/16,172.16.0.0/12,192.168.0.0/16
   OUT DROP -dest fc00::/7,fe80::/10
   ```

   If computers in your network have public addresses, as is usual with IPv6, add a line `OUT DROP` for those too.
   The machine still reaches the internet, and gets its address by DHCP.
   Nothing can connect to it from outside, which Hyperspanner does not need either.
   To reach it with SSH while the server is down, add `IN SSH(ACCEPT) -source 192.168.1.0/24`.

3. Turn on the firewall for all of Proxmox, in the panel “Firewall” of the datacenter. Without this, no rule has an effect.
   It then also protects the Proxmox hosts, and blocks connections to them from outside their own network.
   So first add [rules for what you need there](https://pve.proxmox.com/pve-docs/chapter-pve-firewall.html).

A machine that exists already keeps its own settings.
Give it the same rules in `/etc/pve/firewall/<its number>.fw`, and set `firewall=1` for its network card in the panel “Hardware”.

To check the rules, run this on a new machine with the address of another computer and an open port there. It has to print `no`:

```sh
timeout 5 bash -c '</dev/tcp/192.168.1.20/22' 2>/dev/null && echo yes || echo no
```

## Set up the server

1. Set `HYPERSPANNER_BACKEND` to `/hyperspanner-proxmox`, the program in the image.
2. Give the server the variables of the next section. It passes them on to the program.
   The examples for [Docker Compose](compose.yaml) and [Kubernetes](kubernetes.yaml) show where they go.

The server makes ten machines at most. The variable `HYPERSPANNER_MAX_MACHINES` changes that number.

If you take the backend away again, the server leaves its machines as they are.

## Settings

The program reads its settings from its environment:

| Variable                        | What it holds                                                                      |
| ------------------------------- | ---------------------------------------------------------------------------------- |
| `HYPERSPANNER_PROXMOX_URL`      | The address of the API, such as `https://proxmox.example.com:8006`                 |
| `HYPERSPANNER_PROXMOX_CA_FILE`  | A file with the certificate of the authority that has signed the API's certificate |
| `HYPERSPANNER_PROXMOX_TOKEN`    | The token, as in `hyperspanner@pve!server=<secret>`                                |
| `HYPERSPANNER_PROXMOX_NODE`     | The node that has the template, on which new machines run                          |
| `HYPERSPANNER_PROXMOX_POOL`     | The pool, such as `hyperspanner`                                                   |
| `HYPERSPANNER_PROXMOX_STORAGE`  | The storage for the disks, such as `local-lvm`                                     |
| `HYPERSPANNER_PROXMOX_TEMPLATE` | The template's number, such as `9000`                                              |

Proxmox signs its certificate itself, and its authority's certificate is in `/etc/pve/pve-root-ca.pem` on the host.
If you have given the API a certificate from an authority of your own, use the certificate of that authority.
Leave out `HYPERSPANNER_PROXMOX_CA_FILE` if the API has a certificate that every system accepts, such as one from Let's Encrypt.
The address has to have a name or an IP address that is in the certificate.

## How it works

The program writes the machine's ID into the description of each machine that it makes, on a line that begins with `hyperspanner-machine:`.
It finds its machines by that line, and only in the pool.
Other machines in the pool stay as they are.
If you copy a machine, remove the line from the copy's description: with two machines of the same ID, each action fails.

Through the guest agent, the program writes the server's address and a token into the file `/var/lib/hyperspanner/join`, which only root can read.
The service `hyperspanner-join` on the machine waits for that file.
It then installs the runner from the server, joins the server, and deletes the file.
If the installer fails, the service tries again every ten seconds for an hour.
On the machine, `journalctl --identifier hyperspanner-join` shows why.

If the Proxmox host itself goes down while it copies the template, an unfinished machine with a lock can stay behind outside the pool.
The program cannot see that one, so delete it by hand.
