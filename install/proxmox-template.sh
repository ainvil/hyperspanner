#!/bin/sh
# Builds the template for the machines that Hyperspanner creates on Proxmox VE. Run it as root on the Proxmox host:
#   sh proxmox-template.sh <free number for the template> <storage> <bridge>
# server/docs/deploy/proxmox.md has the other steps.
set -eu

IMAGES=https://cloud-images.ubuntu.com/releases/resolute/release
IMAGE=ubuntu-26.04-server-cloudimg-amd64.img

fail() {
  echo "proxmox-template.sh: $*" >&2
  exit 1
}

# This runs on the new machine, once, as root.
setup() {
  cat <<'SETUP'
#!/bin/sh
set -eu
export HOME=/root DEBIAN_FRONTEND=noninteractive
apt() { apt-get -o DPkg::Lock::Timeout=600 -y "$@"; }

# The guest agent comes first, so that the Proxmox host can look into the machine if something below fails.
apt update
apt install qemu-guest-agent

curl -fsSL -o /etc/apt/keyrings/nodesource.asc https://deb.nodesource.com/gpgkey/nodesource.gpg.key
echo 'deb [signed-by=/etc/apt/keyrings/nodesource.asc] https://deb.nodesource.com/node_24.x nodistro main' \
  >/etc/apt/sources.list.d/nodesource.list
apt update
apt upgrade
apt install docker.io docker-buildx docker-compose-v2 git gh nodejs openssh-server
npm install --global --ignore-scripts @earendil-works/pi-coding-agent
usermod --append --groups docker ubuntu
loginctl enable-linger ubuntu

# The guest agent writes the server's address and a token into the file `join` here.
mkdir --mode=700 /var/lib/hyperspanner
cat >/usr/local/sbin/hyperspanner-join <<'END'
#!/bin/sh
# Installs Hyperspanner's runner from the server and joins the server, with the address and the token from the file.
set -u
file=/var/lib/hyperspanner/join

join() {
  # A line without its end is still being written.
  { read -r server && read -r token; } <"$file" || return 1
  # The token is not an argument, since other users of the machine can see arguments.
  printf '%s\n' "$token" | runuser --login ubuntu --command "
    read -r HYPERSPANNER_TOKEN && export HYPERSPANNER_TOKEN &&
    installer=\$(curl -fsSL '$server/install-runner.sh') && sh -c \"\$installer\""
}

until join; do
  # The token works for an hour.
  if [ -z "$(find "$file" -mmin -60)" ]; then
    echo "gives up, since the token is too old" >&2
    rm -f "$file"
    exit 1
  fi
  sleep 10
done
rm "$file"
END
chmod 755 /usr/local/sbin/hyperspanner-join

cat >/etc/systemd/system/hyperspanner-join.service <<'END'
[Unit]
Description=Join a Hyperspanner server
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/hyperspanner-join
END
cat >/etc/systemd/system/hyperspanner-join.path <<'END'
[Unit]
Description=Wait for the address and the token of a Hyperspanner server

[Path]
PathExists=/var/lib/hyperspanner/join

[Install]
WantedBy=multi-user.target
END
systemctl enable hyperspanner-join.path

# Proxmox gives the network card the name eth0.
# Without this, Linux names it after its slot, and cannot rename it on a clone's first start.
# Linux then waits two minutes for eth0 before the machine joins, and does not shut down meanwhile.
echo 'GRUB_CMDLINE_LINUX="$GRUB_CMDLINE_LINUX net.ifnames=0"' >/etc/default/grub.d/60-hyperspanner.cfg
update-grub

# Each clone makes its own identity when it starts for the first time.
apt clean
cloud-init clean --logs --machine-id
fstrim --all || true
poweroff
SETUP
}

[ $# = 3 ] || fail "usage: sh proxmox-template.sh <free number for the template> <storage> <bridge>"
vmid=$1 storage=$2 bridge=$3
if [ "$(id -u)" != 0 ] || ! command -v qm >/dev/null; then fail "run this as root on the Proxmox host"; fi
! qm status "$vmid" >/dev/null 2>&1 || fail "there is a machine $vmid already"

dir=$(mktemp -d -p /var/tmp)
trap 'rm -rf "$dir"' EXIT
echo "Downloading $IMAGE"
curl -fsS -o "$dir/$IMAGE" "$IMAGES/$IMAGE"
curl -fsS -o "$dir/SHA256SUMS" "$IMAGES/SHA256SUMS"
(cd "$dir" && grep -F " *$IMAGE" SHA256SUMS | sha256sum --check --quiet) || fail "the download is damaged"

# A second disk, from which cloud-init takes the script.
mkdir "$dir/seed"
setup >"$dir/seed/user-data"
echo "instance-id: hyperspanner-template" >"$dir/seed/meta-data"
genisoimage -quiet -volid cidata -joliet -rock -output "$dir/seed.raw" "$dir/seed"

qm create "$vmid" --name hyperspanner-template --ostype l26 --agent enabled=1 --cpu host --cores 2 --memory 2048 \
  --net0 "virtio,bridge=$bridge" --scsihw virtio-scsi-single --serial0 socket --vga serial0 --boot order=scsi0 \
  --scsi0 "$storage:0,import-from=$dir/$IMAGE,discard=on,iothread=1" \
  --scsi1 "$storage:0,import-from=$dir/seed.raw"
qm disk resize "$vmid" scsi0 16G
qm start "$vmid"

echo "Installing the programs on machine $vmid, which takes some minutes. To watch it: qm terminal $vmid"
end=$(($(date +%s) + 1800))
while [ "$(qm status "$vmid")" != "status: stopped" ]; do
  [ "$(date +%s)" -lt "$end" ] ||
    fail "the machine has not finished within 30 minutes. Its log says why: qm guest exec $vmid -- tail /var/log/cloud-init-output.log
  To try again, delete it first: qm stop $vmid && qm destroy $vmid"
  sleep 5
done

qm disk unlink "$vmid" --idlist scsi1 --force 1
qm set "$vmid" --ide2 "$storage:cloudinit" --ipconfig0 ip=dhcp --ciupgrade 0
qm template "$vmid"
echo "The template $vmid is ready"
