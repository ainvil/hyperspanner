# The machine of TestProjectExamples, with what install/proxmox-template.sh gives a new one, as far as the examples need it.
# The program bao is for the example with Ansible, which expects it.
FROM node:24-bookworm-slim AS node
FROM openbao/openbao:2.7.4 AS bao

FROM ubuntu:26.04
RUN apt-get update \
  && apt-get install -y --no-install-recommends systemd systemd-sysv libpam-systemd dbus-user-session polkitd \
    ca-certificates curl sudo git docker.io docker-compose-v2 \
  && rm -rf /var/lib/apt/lists/*
COPY --from=node /usr/local/bin/node /usr/bin/node
COPY --from=bao /usr/bin/bao /usr/local/bin/bao
RUN useradd --create-home --shell /bin/bash --groups docker tester \
  && echo 'tester ALL=(ALL) NOPASSWD:ALL' >/etc/sudoers.d/tester \
  && mkdir -p /var/lib/systemd/linger && touch /var/lib/systemd/linger/tester
# This file of Ubuntu's image keeps packages from starting their services, which a machine does not have.
RUN rm -f /usr/sbin/policy-rc.d
# Docker cannot keep its images in the file system of a container.
VOLUME /var/lib/docker /var/lib/containerd
# What systemd takes as the order to shut down.
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
