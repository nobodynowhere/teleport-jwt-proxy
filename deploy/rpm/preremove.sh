#!/bin/sh
# The old package also runs this script during upgrades.
if [ "$1" = 0 ] && [ -d /run/systemd/system ]; then
    systemctl disable --now teleport-jwt-proxy.service dex.service || :
fi
