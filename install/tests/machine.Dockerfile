# The machine of linux.test.ts: systemd, curl, Git, Node, a fake pi, and a user with an empty home folder.
FROM node:24-bookworm-slim
RUN apt-get update \
  && apt-get install -y --no-install-recommends systemd systemd-sysv libpam-systemd dbus-user-session polkitd curl git \
  && rm -rf /var/lib/apt/lists/*
RUN useradd --create-home --shell /bin/bash tester
COPY host/tests/fake-pi /opt/fake-pi
COPY install/tests/forward.mjs /opt/forward.mjs
RUN ln -s /opt/fake-pi/fake-pi.mjs /usr/local/bin/pi
# What systemd takes as the order to shut down.
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
