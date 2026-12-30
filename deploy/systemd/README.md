# Install the combined RPM on the OpenBao host

Use this guide for a single native OpenBao instance on Oracle Linux 9
x86_64. The RPM adds the proxy and Dex as two independently supervised
services. It leaves OpenBao's listener, data and service unchanged.

## 1. Build and transfer

From the repository root with Go 1.27.5 and Mage 1.17.2, run
`mage release` for all artifacts or `mage release -skipcontainer`
(equivalently `mage rpm`) for just the RPM.
Without Mage use `go run github.com/magefile/mage@v1.17.2 rpm`.
Only the build machine needs Go and access to GitHub and the Go module
proxy. Keep private configuration outside the checkout.

```sh
set -e
mage rpm
rpm_file=teleport-jwt-proxy-0.4.0-1.el9.x86_64.rpm
(cd dist && sha256sum -c "$rpm_file.sha256" && cat "$rpm_file.sha256")
target=your-user@openbao-test.example.com
stage=$(ssh "$target" 'mktemp -d "$HOME/teleport-install.XXXXXXXX"')
test -n "$stage"
printf 'Remote staging directory %s\n' "$stage"
scp "dist/$rpm_file" "dist/$rpm_file.sha256" "$target:$stage/"
ssh "$target"
```

On macOS substitute `shasum -a 256` for `sha256sum`. On the server,
enter the printed staging directory. If building on the server itself,
skip the transfer and enter `dist/`.

## 2. Check existing services

```sh
uname -sm
sudo ss -ltnp '( sport = :443 or sport = :8443 or sport = :5556 or sport = :9091 or sport = :8200 )'
systemctl list-unit-files openbao.service dex.service teleport-jwt-proxy.service
```

Leave OpenBao on its existing port (often 8200). Check that the proxy
can bind 127.0.0.1:443 and 127.0.0.1:9091, that Dex can bind
127.0.0.1:5556, and that the application listener can use 8443. A wildcard
listener can occupy loopback too. Resolve conflicts before starting.

**Migrating from the v0.3.0 installer.** Check for an existing Dex instance
before using the bundled one. Back up configs, keys, unit overrides and the
Dex database. During a maintenance window, stop and disable the old proxy
and Dex services. Preserve their customizations and move the old unit
files out of `/etc/systemd/system/` before the first RPM installation.
That directory overrides the packaged units, so the RPM checks for the
two legacy unit files. Retire old binaries in `/usr/local/bin/` after
verification. Check retained account and group memberships and compare
the existing configs with the examples before starting.

## 3. Install with DNF

Compare the SHA-256 checksum with the build machine's record. These are
unsigned local builds. Use your normal signing pipeline for a managed
repository. Ensure OS dependencies are installed or available to DNF.

```sh
set -e
rpm_file=teleport-jwt-proxy-0.4.0-1.el9.x86_64.rpm
sha256sum -c "$rpm_file.sha256"
rpm -qp --scripts "$rpm_file"
sudo dnf install "./$rpm_file"
/usr/bin/teleport-jwt-proxy --version
/usr/bin/dex version
rpm -qc teleport-jwt-proxy
```

Expect proxy 0.4.0 and Dex v2.46.1. DNF installs both services without
starting them. The docs and examples are under
`/usr/share/doc/teleport-jwt-proxy/`. Keep secrets in the root-owned
configuration directories. Review any `.rpmnew` files during upgrades.

## 4. Configure local routing before starting

These loopback settings require OpenBao and the proxy to share the host
network namespace. For a separate container network or additional OpenBao
nodes use the [private network layout](../../README.md#1-plan-dns-using-hosts-files)
and allow the actual peers instead.

1. On the OpenBao host only, arrange for the public issuer name to resolve
   to the local proxy. For example, add `127.0.0.1 dex.example.com` to
   `/etc/hosts` after checking for conflicting entries. Verify with
   `getent ahostsv4 dex.example.com`. If OpenBao uses an outbound HTTPS
   proxy, ensure the issuer hostname bypasses it. Leave browser resolution
   pointing to Teleport.
2. Edit `/etc/teleport-jwt-proxy/config.yaml`. Change just the two fields
   below under the existing backchannel. Retain its TLS settings and
   `allow_userinfo: false`. Local requests share the same source IP, so a
   loopback CIDR alone cannot distinguish OpenBao from other host processes.

   ```yaml
   listeners:
     backchannel:
       address: 127.0.0.1:443
       allowed_cidrs: ["127.0.0.1/32"]
   ```

3. Keep the public issuer URL `https://dex.example.com` consistent in
   Dex, the proxy and OpenBao. Replace example names everywhere. Point
   the Teleport App Service's Dex origin at the test host on 8443. Set
   the proxy's application CIDRs to the App Service's actual TCP peers.
   Configure the exact origin audience, Teleport issuer and JWKS URL.
   Leave the OpenBao origin on its existing listener.
4. Edit `/etc/dex/config.yaml`. Keep Dex on `127.0.0.1:5556`, configure
   the OpenBao redirects and client secret, and
   [choose PostgreSQL or a temporary memory store](../../README.md#choose-dex-storage).
5. [Install TLS material](../../README.md#tls) and
   [restrict loopback port 5556 to the proxy UID](../../README.md#critical-protect-the-dex-upstream)
   before starting Dex. Limit 8443 to Teleport App Service peers. This
   single-host configuration requires no external inbound rule for 443.

## 5. Start and test

```sh
sudo -u teleport-jwt-proxy /usr/bin/teleport-jwt-proxy --check-config
sudo systemctl start dex.service
sudo systemctl start teleport-jwt-proxy.service
sudo systemctl status --no-pager dex.service teleport-jwt-proxy.service
curl --noproxy '*' -fsS http://127.0.0.1:9091/readyz
curl --noproxy '*' -fsS https://dex.example.com/.well-known/openid-configuration
curl --noproxy '*' -sS -o /dev/null -w '%{http_code}\n' https://dex.example.com/auth
```

Use the real issuer hostname. Provide `--cacert /path/to/issuer-ca.pem`
if the issuing CA is private and absent from the system trust store.
Expect `ready`, discovery JSON with the correct issuer, and HTTP 404 for
the browser authorization route. If a check fails, inspect
`sudo journalctl -u dex -u teleport-jwt-proxy -n 100 --no-pager`.
A startup migration failure requires checking the database permissions,
credentials and CA. Readiness alone cannot validate a full login.

Continue with [Teleport application registration](../../README.md#4-publish-teleport-apps)
and the [OpenBao OIDC setup](../../examples/openbao.md). Review existing
auth mounts before enabling OIDC. Retain existing login methods during
testing. After a successful persistent setup, enable both services at
boot with `sudo systemctl enable dex.service teleport-jwt-proxy.service`.

## 6. Upgrades and removal

Review Dex database migrations and back up the database before upgrades.
Install a newer RPM with `sudo dnf upgrade ./<new-package>.rpm` using its
actual path. Review the configuration and run the config check. The RPM
does not automatically restart running services. Restart Dex and then
the proxy in a maintenance window. Repeat the tests above.

Final removal with `sudo dnf remove teleport-jwt-proxy` disables and stops
both units on a running system. Service accounts, the external database
and operator-provided TLS material remain. Protect backups and modified
configuration saved as `.rpmsave` files.
