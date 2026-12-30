# Install the combined RPM on the OpenBao host

Use this guide for a single native OpenBao instance on Oracle Linux 9
x86_64. The RPM adds the proxy and Dex as two independently supervised
services. It leaves OpenBao's listener, data and service unchanged.

If DNF has already installed the RPM, check the listeners in step 2 and
continue with step 4. For a quick command reference, run
`man teleport-jwt-proxy`. On minimal OL9 installations the `man` command
is provided by `man-db`.

## 1. Plan access

| Caller | Destination in this example | Purpose |
|---|---|---|
| Browser | `https://dex.labapps.sub.example.com` at Teleport | OIDC sign-in |
| Teleport App Service | `https://bost-vault-01.sub.example.com:8443` | JWT validation |
| OpenBao | Same issuer hostname via `127.0.0.1:443` | Discovery, keys and token exchange |
| JWT proxy | `http://127.0.0.1:5556` | Dex |
| Local monitoring | `http://127.0.0.1:9091` | Health, readiness and metrics |

Arrange DNS and firewall access from the proxy to the Teleport JWKS
endpoint over HTTPS and from Dex to PostgreSQL, normally on TCP 5432.
Identify the Teleport cluster name and the actual source IPs seen by
the proxy. Keep existing OpenBao login methods available during testing.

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
the retained configs with any new RPM defaults before starting.

## 3. Install with DNF

Compare the SHA-256 checksum with the build machine's record. These are
unsigned local builds. Use your normal signing pipeline for a managed
repository. Ensure OS dependencies are installed or available to DNF.

```sh
set -e
rpm_file=teleport-jwt-proxy-0.4.0-2.el9.x86_64.rpm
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

This example runs OpenBao, Dex and the JWT proxy on
`bost-vault-01.sub.example.com`. Browsers resolve
`dex.labapps.sub.example.com` to the Teleport server. Use the same public
URL for OIDC everywhere, including on the OpenBao host.

These loopback settings require OpenBao and the proxy to share the host
network namespace. For separate hosts or container networks, bind the
backchannel to a reachable private interface, resolve the issuer to that
address on each OpenBao node and allow only their actual source CIDRs.

1. On the OpenBao host only, arrange for the public issuer name to resolve
   to the local proxy. Add `127.0.0.1 dex.labapps.sub.example.com` to
   `/etc/hosts` after checking for conflicting entries. Verify with
   `getent ahostsv4 dex.labapps.sub.example.com`. If OpenBao uses an outbound HTTPS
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

3. In the same proxy file, update these values. The audience is the URL
   Teleport uses to reach the proxy. The public issuer is the URL the
   browser uses to reach Dex through Teleport.

   ```yaml
   public_issuer: https://dex.labapps.sub.example.com
   authentication:
     jwt:
       audiences: ["https://bost-vault-01.sub.example.com:8443"]
   ```

   Preserve the other JWT settings. Set `authentication.jwt.issuer` to
   the actual Teleport cluster name and `authentication.jwt.jwks_url` to
   `https://teleport.example.com/.well-known/jwks.json` using your Teleport
   Proxy hostname. Set `listeners.application.allowed_cidrs` to the actual
   TCP source addresses of your App Service agents. Keep this list nonempty.
4. In `/etc/dex/config.yaml` set `issuer: https://dex.labapps.sub.example.com`
   and keep `web.http: 127.0.0.1:5556`. In `staticClients`, keep client ID
   `openbao` and set its secret to a fresh value generated in a private
   terminal with `openssl rand -hex 32`. Use that same secret in OpenBao.
   Keep the file owned by root:dex with mode 0640.
5. Set the client UI redirect to
   `https://openbao.labapps.sub.example.com/ui/vault/auth/oidc/oidc/callback`
   using your actual public OpenBao hostname. Keep the localhost CLI
   redirect only if you also allow CLI login in OpenBao.

### Choose Dex storage

Only Dex needs storage. The JWT proxy is stateless. This setup leaves
OpenBao's storage and Teleport's identity data alone. Dex stores sensitive
OIDC state including signing keys, authorization requests and codes.

**Persistent deployment.** Use the PostgreSQL configuration in
`/etc/dex/config.yaml`. An existing PostgreSQL server is
fine. Give Dex its own database and login. Keep its password separate
from the OAuth client secret. Dex [runs migrations automatically](https://dexidp.io/docs/configuration/storage/#sql)
when it connects. It needs to create and alter its tables. Back up an
existing Dex database before upgrading because migrations have no automatic
rollback.

For a fresh database, run the following in an administrator's `psql`
session after checking that both names are available. The
[`\password` prompt](https://www.postgresql.org/docs/current/app-psql.html)
keeps the password out of command history.

```sql
CREATE ROLE dex LOGIN;
\password dex
CREATE DATABASE dex OWNER dex;
\connect dex
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO dex;
```

Allow the Dex host to connect to that database as the Dex role over TLS
(default TCP 5432). Configure PostgreSQL access rules and the firewall for
the actual Dex source address. On the Dex host, set `storage.config` in
`/etc/dex/config.yaml` to the database hostname, port, database, user and
password. Keep `ssl.mode: verify-full` and `ssl.caFile: /etc/dex/postgres-ca.pem`.
Use a hostname covered by the [database server certificate](https://www.postgresql.org/docs/current/libpq-ssl.html).
Install its issuing CA after the installer creates the Dex account.

```sh
sudo install -o root -g dex -m 0640 postgres-ca.pem /etc/dex/postgres-ca.pem
```

If the PostgreSQL client is available, test from the Dex host with the
real hostname and enter the database password when prompted. Expect
`dex`, `dex` and true for both schema privileges with the default names.

```sh
sudo -u dex psql -X -W \
  'host=postgres.example.com port=5432 dbname=dex user=dex sslmode=verify-full sslrootcert=/etc/dex/postgres-ca.pem' \
  -c "SELECT current_database(), current_user, has_schema_privilege('public', 'USAGE'), has_schema_privilege('public', 'CREATE');"
```

**Temporary single-instance test.** To test login before PostgreSQL is
available, replace the entire `storage` block in `/etc/dex/config.yaml`
with the following. Leave the rest of the file intact.

```yaml
storage:
  type: memory
```

Skip the database and its CA for this test. Keep both proxy listeners on
TLS. Restarting Dex discards signing keys and pending authorization state.
Switching to PostgreSQL starts a separate store. Repeat the login test
after switching. Use persistent storage for ongoing deployments.

### Protect the Dex listener before starting either service

Dex trusts the identity headers on port 5556. Another local user who can
reach that port can bypass the JWT proxy. Keep Dex on loopback and allow
only the proxy's dedicated UID to connect. Limit inbound TCP 8443 to the
Teleport App Service peers. The single-host layout needs no external
inbound access to the backchannel on 443.

Example nftables rule fragment for a dedicated systemd host, to incorporate
into an existing audited firewall configuration:

```sh
id -u teleport-jwt-proxy
```

```nft
# Replace 987 with the numeric service UID returned above.
table inet dex_local_guard {
  chain output {
    type filter hook output priority filter; policy accept;
    oifname "lo" tcp dport 5556 meta skuid != 987 reject
  }
}
```

Validate the fragment with `sudo nft -c -f /path/to/fragment.nft` and
apply it through your persistent firewall configuration before starting
Dex. The check alone installs no rules. Preserve existing firewall rules
and keep SELinux enforcing. Verify access after startup in step 5.

### Generate and install TLS certificates

Two servers answer for the same public name. Each keeps its own private
key. The JWT proxy can use one certificate for both of its listeners.

| Connection | TLS terminates at | DNS name the client verifies |
|---|---|---|
| Browser → Teleport, port 443 | Teleport Proxy or its load balancer | `dex.labapps.sub.example.com` |
| Teleport App Service → JWT proxy, port 8443 | `bost-vault-01` | `bost-vault-01.sub.example.com` |
| OpenBao → JWT proxy, port 443 via loopback | `bost-vault-01` | `dex.labapps.sub.example.com` |

#### A. Check the public Teleport certificate

Run this from a workstation that resolves the Dex name to Teleport.
The OpenBao host has a loopback override and would check the other server.

```sh
openssl s_client -connect dex.labapps.sub.example.com:443 \
  -servername dex.labapps.sub.example.com \
  -verify_hostname dex.labapps.sub.example.com -verify_return_error </dev/null
```

Look for `Verify return code: 0 (ok)`. An existing trusted
`*.labapps.sub.example.com` certificate covers this app. If verification
succeeds, continue with B. If it fails, check DNS, expiry, issuer trust and
the certificate names before requesting a new certificate.

If the name is missing, use the [existing Teleport certificate manager](https://goteleport.com/docs/enroll-resources/application-access/protect-apps/connecting-apps/)
to add coverage. For manually managed TLS on the Teleport Proxy, create
a separate key and request for the new app in a fresh private directory
on that server. Submit only the CSR to a CA trusted by browser clients.

```sh
umask 077
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out dex-app.key
openssl req -new -sha256 -key dex-app.key -out dex-app.csr \
  -subj '/CN=dex.labapps.sub.example.com' \
  -addext 'subjectAltName=DNS:dex.labapps.sub.example.com'
```

Install the returned leaf followed by its intermediate certificates as
`dex-app-fullchain.pem`. For a self-hosted Teleport Proxy that already uses
[manual HTTPS keypairs](https://goteleport.com/docs/reference/deployment/config/),
append the pair to the existing `proxy_service.https_keypairs` list.
Keep the other keypairs and leave the main Teleport hostname covered.
The paths below assume a protected directory readable by that service.

```yaml
proxy_service:
  https_keypairs:
    - key_file: /etc/teleport/tls/dex-app.key
      cert_file: /etc/teleport/tls/dex-app-fullchain.pem
```

Validate and reload the TLS terminator using its normal rollout procedure,
then repeat the workstation check. If a load balancer terminates TLS,
manage the certificate there. Leave the Teleport App Service's
`app_service.apps` settings for step 6.

#### B. Generate the JWT proxy key and certificate request

On `bost-vault-01.sub.example.com`, run the following as the installation
operator. Keep the private working directory outside the checkout. Save
its path so you can resume after the CA responds.

```sh
umask 077
tls_work=$(mktemp -d "$HOME/jwt-proxy-tls.XXXXXXXX")
cd "$tls_work"
pwd
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out privkey.pem
openssl req -new -sha256 -key privkey.pem -out jwt-proxy.csr \
  -subj '/CN=bost-vault-01.sub.example.com' \
  -addext 'subjectAltName=DNS:bost-vault-01.sub.example.com,DNS:dex.labapps.sub.example.com' \
  -addext 'extendedKeyUsage=serverAuth'
openssl req -in jwt-proxy.csr -noout -verify -text
```

Check that both DNS names appear under **Subject Alternative Name**.
OpenBao still verifies the DNS name when it connects to `127.0.0.1`.
The service starts unattended, so protect its unencrypted key with file
permissions. Send only `jwt-proxy.csr` to your internal CA. Request a TLS
server certificate that includes both DNS names.

Save the returned leaf as `server.pem`, the issuing intermediates in order
as `intermediates.pem`, and the verified public root as `issuer-ca.pem`.
Build the served chain with the leaf first. Keep the root separate.

```sh
cat server.pem intermediates.pem > fullchain.pem
```

If the root directly signed the leaf, use `cp server.pem fullchain.pem`.
With a CA-issued certificate, skip to D.

#### C. Optional isolated lab CA

If you have no internal CA for the test, use a separate, protected lab
signing machine. Transfer the CSR there, inspect it, and run these
commands in a fresh directory. OpenSSL prompts for a passphrase to
encrypt the CA key. Use this CA only for the isolated test.

```sh
umask 077
openssl req -in jwt-proxy.csr -noout -verify -text
openssl req -x509 -newkey rsa:3072 -sha256 -days 30 \
  -keyout lab-ca.key -out issuer-ca.pem -subj '/CN=JWT Proxy Lab CA' \
  -addext 'basicConstraints=critical,CA:TRUE,pathlen:0' \
  -addext 'keyUsage=critical,keyCertSign,cRLSign'
cat > server.ext <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:bost-vault-01.sub.example.com,DNS:dex.labapps.sub.example.com
EOF
openssl x509 -req -in jwt-proxy.csr -CA issuer-ca.pem -CAkey lab-ca.key \
  -CAcreateserial -days 14 -sha256 -extfile server.ext -out server.pem
openssl x509 -in issuer-ca.pem -noout -fingerprint -sha256
```

Keep `lab-ca.key` on the signing machine. Return only `server.pem` and
`issuer-ca.pem` to the working directory on `bost-vault-01`. Confirm the
CA fingerprint through a trusted channel. Run `cp server.pem fullchain.pem`
there. Remove lab trust when testing ends.

#### D. Verify and install the JWT proxy certificate

Back in the private working directory on `bost-vault-01`, confirm the
issued certificate lists **both** DNS names under Subject Alternative Name.
Check the expiry date and chain using OpenSSL 3. Both hostname checks must
print `server.pem: OK`. The proxy's config check also loads the key pair.

```sh
set -e
openssl x509 -in server.pem -noout -dates -ext subjectAltName
for name in bost-vault-01.sub.example.com dex.labapps.sub.example.com; do
  openssl verify -CAfile issuer-ca.pem -untrusted fullchain.pem \
    -purpose sslserver -verify_hostname "$name" server.pem
done
tls_dir=/etc/teleport-jwt-proxy/tls
sudo install -o root -g teleport-jwt-proxy -m 0640 fullchain.pem "$tls_dir/fullchain.pem"
sudo install -o root -g teleport-jwt-proxy -m 0640 privkey.pem "$tls_dir/privkey.pem"
sudo -u teleport-jwt-proxy /usr/bin/teleport-jwt-proxy --check-config
```

The RPM creates `$tls_dir`. Both listener sections in the supplied proxy
YAML already point to these files. Secure or remove the staging copy of
the private key after installation. Restart the JWT proxy on renewal.

#### E. Configure client trust

* **Teleport App Service on 8443.** Its process must trust the CA that
  signed `server.pem`. If the CA is already trusted, skip the trust-store
  change. For a dedicated OL9 agent where system-wide trust is approved,
  transfer the verified public CA certificate to that agent and follow
  [Oracle's trust-store procedure](https://docs.oracle.com/en/operating-systems/oracle-linux/certmanage/manually_adding_trusted_certificates.html).
  Restart the agent when applying step 6. Leave TLS verification enabled.

  ```sh
  sudo install -o root -g root -m 0644 issuer-ca.pem /etc/pki/ca-trust/source/anchors/jwt-proxy-ca.pem
  sudo update-ca-trust extract
  ```

* **OpenBao on 443.** If its process does not already trust this CA,
  include `oidc_discovery_ca_pem=@/path/to/issuer-ca.pem` in the
  OIDC configuration command in `openbao.md` in step 6.
  The path is on the machine running the Bao CLI. For the step 5 HTTPS
  checks, add `--cacert "$tls_work/issuer-ca.pem"` to each curl command.
* **JWT proxy fetching Teleport JWKS.** The optional
  `authentication.jwt.ca_file` is for the CA of the Teleport JWKS endpoint.
  It serves a separate purpose from the new listener certificate.

## 5. Start and test

```sh
sudo -u teleport-jwt-proxy /usr/bin/teleport-jwt-proxy --check-config
sudo systemctl start dex.service
sudo systemctl start teleport-jwt-proxy.service
sudo systemctl status --no-pager dex.service teleport-jwt-proxy.service
curl --noproxy '*' -fsS http://127.0.0.1:9091/readyz
curl --noproxy '*' -fsS https://dex.labapps.sub.example.com/.well-known/openid-configuration
curl --noproxy '*' -sS -o /dev/null -w '%{http_code}\n' https://dex.labapps.sub.example.com/auth
```

Use the real issuer hostname. Provide `--cacert /path/to/issuer-ca.pem`
if the issuing CA is private and absent from the system trust store.
Expect `ready`, discovery JSON with the correct issuer, and HTTP 404 for
the browser authorization route. If a check fails, inspect
`sudo journalctl -u dex -u teleport-jwt-proxy -n 100 --no-pager`.
A startup migration failure requires checking the database permissions,
credentials and CA. Readiness alone cannot validate a full login.

Run `sudo -u teleport-jwt-proxy /usr/bin/teleport-jwt-proxy -probe=readyz`
to check that the proxy has usable signing keys and can reach Dex.
From a separate unprivileged account, the following request must fail
to connect. Any HTTP response means the loopback restriction needs fixing
before you publish Dex.

```sh
curl --noproxy '*' --connect-timeout 3 http://127.0.0.1:5556/keys
```

## 6. Same-host teleport.yaml example

Edit the active `teleport.yaml` or `teleport.yml` on the **Teleport App
Service** that publishes OpenBao. If OpenBao is already listed, make two
changes in the existing `app_service.apps` list.

1. Back up the file and add the `dex` entry below. Teleport forwards browser requests to
   the JWT proxy on port 8443 and includes the user's roles in the JWT.
2. Append `dex` to the existing OpenBao entry's `required_apps` list.
   Keep the existing name, URI, public address, labels and other settings.

The complete subsection below assumes OpenBao listens on HTTPS port 8200.
`openbao.labapps.sub.example.com` is an example for its existing public name.

```yaml
app_service:
  enabled: yes
  apps:
    - name: dex
      uri: https://bost-vault-01.sub.example.com:8443
      public_addr: dex.labapps.sub.example.com
      rewrite:
        jwt_claims: roles

    - name: openbao
      uri: https://bost-vault-01.sub.example.com:8200
      public_addr: openbao.labapps.sub.example.com
      required_apps:
        - dex
```

When a user launches OpenBao from the Teleport web UI, Teleport also
requests a session for the app named `dex`. The user must have access
to both apps. Make sure Teleport RBAC allows the intended users to reach
each app. The RPM also includes a generic static example in
`/usr/share/doc/teleport-jwt-proxy/teleport-apps.yaml`.

### Validate the App Service configuration

From the App Service host, expect HTTP 401 from the origin without a
Teleport assertion. A 403 suggests a source CIDR mismatch. Resolve any
TLS errors before continuing.

```sh
curl --noproxy '*' -sS -o /dev/null -w '%{http_code}\n' https://bost-vault-01.sub.example.com:8443/auth
```

For a systemd-managed
agent validate the complete file and restart one agent at a time. Use
the actual file path and unit name on that host.

```sh
config=/etc/teleport.yaml
sudo teleport configure --test="$config" &&
  sudo systemctl restart teleport.service &&
  sudo systemctl status --no-pager teleport.service
```

### Connect OpenBao and verify access

1. Check both apps appear in the Teleport UI or `tsh apps ls` for a test
   user. Review existing OpenBao auth mounts before enabling OIDC.
2. Follow the commands in `/usr/share/doc/teleport-jwt-proxy/openbao.md`
   for the OIDC role and external groups. Replace `dex.example.com` with
   `dex.labapps.sub.example.com` and `bao.example.com` with the actual
   OpenBao app hostname. Use the client secret and exact redirect URIs
   configured in step 4. Map each approved group to a specific policy.
3. Launch OpenBao from Teleport, select OIDC and verify sign-in without
   a second password prompt. Check both allowed and denied paths with two
   test users who have different roles. Existing OpenBao tokens may remain
   valid until expiry or revocation after a Teleport role change.
4. After a successful persistent setup, enable both services at boot with
   `sudo systemctl enable dex.service teleport-jwt-proxy.service`.

## 7. Upgrades and removal

Review Dex database migrations and back up the database before upgrades.
Install a newer RPM with `sudo dnf upgrade ./<new-package>.rpm` using its
actual path. Review the configuration and run the config check. The RPM
does not automatically restart running services. Restart Dex and then
the proxy in a maintenance window. Repeat the tests above.

Final removal with `sudo dnf remove teleport-jwt-proxy` disables and stops
both units on a running system. Service accounts, the external database
and operator-provided TLS material remain. Protect backups and modified
configuration saved as `.rpmsave` files.
