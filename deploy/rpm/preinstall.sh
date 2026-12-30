#!/bin/sh
set -eu
for name in dex teleport-jwt-proxy; do
    if [ "$1" = 1 ] && [ -f "/etc/systemd/system/$name.service" ]; then
        echo "Review and migrate /etc/systemd/system/$name.service before installing the RPM. It overrides the packaged unit." >&2
        exit 1
    fi
    if getent passwd "$name" >/dev/null; then
        if [ "$(id -u "$name")" = 0 ] || [ "$(id -gn "$name")" != "$name" ]; then
            echo "Existing $name account must be non-root with its own primary group." >&2
            exit 1
        fi
    else
        getent group "$name" >/dev/null || groupadd --system "$name"
        useradd --system --gid "$name" --no-create-home --home-dir "/var/lib/$name" --shell /sbin/nologin "$name"
    fi
done
