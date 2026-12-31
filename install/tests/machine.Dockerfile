# The remote machine of linux.test.ts: systemd, sshd, Node, a fake pi, and a user with an empty home folder.
FROM node:24-bookworm-slim
RUN apt-get update \
  && apt-get install -y --no-install-recommends systemd systemd-sysv libpam-systemd dbus-user-session polkitd openssh-server \
  && rm -rf /var/lib/apt/lists/*
RUN useradd --create-home --shell /bin/bash tester && systemctl enable ssh
COPY host/tests/fake-pi /opt/fake-pi
RUN ln -s /opt/fake-pi/fake-pi.mjs /usr/local/bin/pi
CMD ["/sbin/init"]
