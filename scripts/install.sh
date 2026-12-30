#!/bin/sh
# Install both proxy and pinned upstream Dex; no service start, DNS,
# firewall or Teleport/OpenBao configuration changes.
set -eu
if [ "$(id -u)" != 0 ]; then
  echo "Run as root on the target Linux host." >&2
  exit 1
fi
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
if [ "$(uname -s)" != Linux ] || [ "$(uname -m)" != x86_64 ]; then
  echo "This bundle requires Linux AMD64." >&2
  exit 1
fi
if [ ! -f "$ROOT/bin/teleport-jwt-proxy" ] || [ ! -f "$ROOT/bin/dex" ] || [ ! -f "$ROOT/bin/SHA256SUMS" ]; then
  echo "Complete release bundle required (run mage release on the build host)." >&2
  exit 1
fi
(cd "$ROOT/bin" && grep -Eq '^[0-9a-f]{64}  teleport-jwt-proxy$' SHA256SUMS && grep -Eq '^[0-9a-f]{64}  dex$' SHA256SUMS && sha256sum -c SHA256SUMS)
for name in teleport-jwt-proxy dex; do
  if ! getent passwd "$name" >/dev/null; then
    if ! getent group "$name" >/dev/null; then
      groupadd --system "$name"
    fi
    useradd --system --gid "$name" --home-dir "/var/lib/$name" --no-create-home --shell /sbin/nologin "$name"
  fi
  if ! getent group "$name" >/dev/null; then
    echo "Existing service account $name has no matching group; resolve before installation." >&2
    exit 1
  fi
done
install -d -m 0750 -o root -g teleport-jwt-proxy /etc/teleport-jwt-proxy /etc/teleport-jwt-proxy/tls
install -d -m 0750 -o root -g dex /etc/dex
install -d -m 0750 -o dex -g dex /var/lib/dex
install -m 0755 "$ROOT/bin/teleport-jwt-proxy" /usr/local/bin/teleport-jwt-proxy
install -m 0755 "$ROOT/bin/dex" /usr/local/bin/dex
if [ ! -e /etc/teleport-jwt-proxy/config.yaml ]; then
  install -m 0640 -o root -g teleport-jwt-proxy "$ROOT/examples/proxy.yaml" /etc/teleport-jwt-proxy/config.yaml
fi
if [ ! -e /etc/dex/config.yaml ]; then
  install -m 0640 -o root -g dex "$ROOT/examples/dex.yaml" /etc/dex/config.yaml
fi
for n in teleport-jwt-proxy dex; do
  if [ ! -e "/etc/systemd/system/$n.service" ]; then
    install -m 0644 "$ROOT/deploy/systemd/$n.service" "/etc/systemd/system/$n.service"
  else
    echo "Keeping existing /etc/systemd/system/$n.service; compare with bundle."
  fi
done
systemctl daemon-reload
echo "Installed. Configure TLS, service configuration, firewall, and hosts entries before starting."
