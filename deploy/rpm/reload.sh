#!/bin/sh
# Skip offline roots. Do not start or automatically restart either service.
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload || :
fi
