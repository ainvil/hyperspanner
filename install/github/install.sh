#!/bin/sh
# What is left at the address on GitHub from which Hyperspanner was installed before it had a server.
cat >&2 <<'END'
Hyperspanner is not installed from GitHub any more. Your server gives out the installer:

  curl -fsSL https://<your server>/install.sh | sh

Nothing was changed on this computer. How to run a server and how to move to it:
https://github.com/ainvil/hyperspanner#install-and-update
END
exit 1
