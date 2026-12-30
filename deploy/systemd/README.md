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

This guide assumes a working Teleport cluster that already publishes apps
under `*.labapps.sub.example.com`, with DNS and a trusted certificate that
cover the new `dex` name. It makes no changes to the Teleport Proxy Service.
The only Teleport change is on the App Service in step 6.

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
   the Teleport cluster name, shown as `Cluster` in `tsh status`. It is a
   name with no `https://`. Set `authentication.jwt.jwks_url` to
   `https://teleport.example.com/.well-known/jwks.json` using your Teleport
   Proxy hostname.
4. In the same proxy file, set the application allowlist to this host's IP
   address. The supplied `10.10.10.20/32` is a placeholder. If you leave it,
   sign-in fails with **Forbidden**. Find the address with
   `getent ahostsv4 bost-vault-01.sub.example.com`.

   ```yaml
   listeners:
     application:
       allowed_cidrs: ["<host IP address>/32"]
   ```

   If the Teleport App Service runs on another host, use that host's IP.
5. In `/etc/dex/config.yaml` set `issuer: https://dex.labapps.sub.example.com`
   and keep `web.http: 127.0.0.1:5556`. In `staticClients`, keep client ID
   `openbao` and set its secret to a fresh value generated in a private
   terminal with `openssl rand -hex 32`. Use that same secret in OpenBao.
   Keep the file owned by root:dex with mode 0640.
6. Set the client UI redirect to
   `https://openbao.labapps.sub.example.com/ui/vault/auth/oidc/oidc/callback`
   using your actual public OpenBao hostname. Set the same URL in
   `redirectURIs` in `/etc/dex/config.yaml` and in `allowed_redirect_uris`
   on the OpenBao role. The two must match exactly. Keep the localhost CLI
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

These steps create the JWT proxy's own certificate. One certificate covers
both of its listeners. Choose **one** way to get it signed.

| Option | Use it for | Follow |
|---|---|---|
| **CA-issued (preferred)** | Production, and testing whenever your CA can sign it | A, B1, C, D |
| Self-signed | A short test when no CA is available | A, B2, C, D |

| Connection | TLS terminates at | DNS name the client verifies |
|---|---|---|
| Teleport App Service → JWT proxy, port 8443 | `bost-vault-01` | `bost-vault-01.sub.example.com` |
| OpenBao → JWT proxy, port 443 via loopback | `bost-vault-01` | `dex.labapps.sub.example.com` |

#### A. Generate the JWT proxy key and certificate request

On `bost-vault-01.sub.example.com`, run the following as the installation
operator. Keep the private working directory outside the checkout. Save
its path so you can resume later. Both options start here.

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
permissions.

#### B1. CA-issued certificate (preferred)

Send only `jwt-proxy.csr` to your CA. Request a TLS server certificate that
includes both DNS names.

Save the returned leaf as `server.pem`, the issuing intermediates in order
as `intermediates.pem`, and the verified public root as `issuer-ca.pem`.
Build the served chain with the leaf first. Keep the root separate.

```sh
cat server.pem intermediates.pem > fullchain.pem
```

If the root directly signed the leaf, use `cp server.pem fullchain.pem`.
Skip B2 and continue with C.

#### B2. Self-signed certificate (testing only)

Use this instead of B1 when no CA is available. In the same working
directory, sign the request with the proxy's own key.

```sh
cat > server.ext <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:bost-vault-01.sub.example.com,DNS:dex.labapps.sub.example.com
EOF
openssl x509 -req -in jwt-proxy.csr -signkey privkey.pem \
  -days 30 -sha256 -extfile server.ext -out server.pem
cp server.pem fullchain.pem
cp server.pem issuer-ca.pem
```

The certificate is its own issuer, so `issuer-ca.pem` is a copy of it. The
remaining steps use the same file names for both options. It expires after
30 days. Each replacement must be given to OpenBao again. Move to a
CA-issued certificate before production.

#### C. Verify and install the JWT proxy certificate

In the private working directory on `bost-vault-01`, confirm the
certificate lists **both** DNS names under Subject Alternative Name.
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

#### D. Configure client trust

| Client | CA-issued | Self-signed |
|---|---|---|
| Teleport App Service on 8443 | Trust the CA on that host | `insecure_skip_verify: true` on the `dex` app |
| OpenBao on 443 | `oidc_discovery_ca_pem`, if it does not already trust the CA | `oidc_discovery_ca_pem` required |

* **Teleport App Service on 8443.** With a CA-issued certificate, its process
  must trust the issuing CA. If the CA is already trusted, skip the trust-store
  change. For a dedicated OL9 agent where system-wide trust is approved,
  transfer the verified public CA certificate to that agent and follow
  [Oracle's trust-store procedure](https://docs.oracle.com/en/operating-systems/oracle-linux/certmanage/manually_adding_trusted_certificates.html).
  Restart the agent when applying step 6.

  ```sh
  sudo install -o root -g root -m 0644 issuer-ca.pem /etc/pki/ca-trust/source/anchors/jwt-proxy-ca.pem
  sudo update-ca-trust extract
  ```

  With a self-signed certificate, skip the trust-store change and use
  `insecure_skip_verify` as shown in step 6. You can also use that setting
  for initial testing with a CA-issued certificate.

* **OpenBao on 443.** With a self-signed certificate, or a CA that its process
  does not already trust, include `oidc_discovery_ca_pem=@/path/to/issuer-ca.pem`
  in the OIDC configuration command in step 6.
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
```

Run these checks **on the OpenBao host**, where step 4 points the issuer
name at the local backchannel. Use the real issuer hostname. Add
`--cacert /path/to/issuer-ca.pem` to the HTTPS checks if the certificate is
self-signed or its CA is absent from the system trust store.

1. Readiness. Expect `ready`.

   ```sh
   curl --noproxy '*' -fsS http://127.0.0.1:9091/readyz
   ```

2. OIDC discovery. Expect JSON with the correct `issuer`.

   ```sh
   curl --noproxy '*' -fsS https://dex.labapps.sub.example.com/.well-known/openid-configuration
   ```

3. Browser login route. **Expect `404`. This is a pass.** The backchannel
   serves only the endpoints OpenBao needs and refuses `/auth`. Browsers
   reach `/auth` through Teleport and port 8443, which step 6 sets up.

   ```sh
   curl --noproxy '*' -sS -o /dev/null -w '%{http_code}\n' https://dex.labapps.sub.example.com/auth
   ```

If a check fails, inspect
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
3. For testing, keep `insecure_skip_verify: true` on the `dex` entry so a
   self-signed certificate, private CA or name mismatch does not block the login test.
   If the existing OpenBao entry has the same TLS problem, add it there too.

The complete subsection below assumes OpenBao listens on HTTPS port 8200.
`openbao.labapps.sub.example.com` is an example for its existing public name.

```yaml
app_service:
  enabled: yes
  apps:
    - name: dex
      uri: https://bost-vault-01.sub.example.com:8443
      public_addr: dex.labapps.sub.example.com
      insecure_skip_verify: true  # Testing only. Remove before production.
      rewrite:
        jwt_claims: roles

    - name: openbao
      uri: https://bost-vault-01.sub.example.com:8200
      public_addr: openbao.labapps.sub.example.com
      required_apps:
        - dex
```

**Before production**, use a CA-issued certificate, remove
`insecure_skip_verify` and have the App Service trust the issuing CA ([Configure client trust](#d-configure-client-trust)).
While it is set, Teleport does not check which server receives the user's
signed assertion. It affects only the App Service connection to that app.
OpenBao still verifies the certificate on 443.

When a user launches OpenBao from the Teleport web UI, Teleport also
requests a session for the app named `dex`. The user must have access
to both apps. Make sure Teleport RBAC allows the intended users to reach
each app. The RPM also includes a generic static example in
`/usr/share/doc/teleport-jwt-proxy/teleport-apps.yaml`.

### Validate the App Service configuration

From the App Service host, expect HTTP 401 from the origin without a
Teleport assertion. A 403 means this host's IP is missing from
`listeners.application.allowed_cidrs`. Set it as shown in step 4 and restart
the JWT proxy. If you set
`insecure_skip_verify` for testing, add `-k` to this command to match.
Otherwise resolve any TLS errors before continuing.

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

### Connect OpenBao to Dex

Run these commands as an OpenBao administrator in a Bash shell with `bao` and
`jq`. Review existing auth mounts first with `bao auth list`. If `oidc/` is
already in use, do not overwrite its configuration.

This section covers one basic setup. For more examples and detailed
information, see `openbao.md`. The RPM installs it at
`/usr/share/doc/teleport-jwt-proxy/openbao.md`. In the source repository it is
`examples/openbao.md`.

1. Enable OIDC and point it at Dex. At the prompt, paste the client secret
   from `/etc/dex/config.yaml` (step 4). Leave `oidc_client_secret=-` as
   written, because `-` reads the secret from the prompt. Remove the
   `oidc_discovery_ca_pem` line if OpenBao already trusts the CA that issued
   the proxy certificate.

   ```bash
   bao auth enable -path=oidc oidc

   read -r -s -p 'Dex client secret: ' OPENBAO_CLIENT_SECRET
   printf '\n'
   printf '%s' "$OPENBAO_CLIENT_SECRET" | bao write auth/oidc/config \
     oidc_discovery_url=https://dex.labapps.sub.example.com \
     oidc_discovery_ca_pem=@/path/to/issuer-ca.pem \
     oidc_client_id=openbao \
     oidc_client_secret=- \
     default_role=teleport
   unset OPENBAO_CLIENT_SECRET
   ```

2. Create the login role. Replace the hostname with your public OpenBao
   hostname. This URL must match `redirectURIs` in `/etc/dex/config.yaml`
   exactly.

   ```bash
   bao write auth/oidc/role/teleport \
     role_type=oidc \
     user_claim=sub \
     groups_claim=groups \
     oidc_scopes=profile,groups \
     allowed_redirect_uris="https://openbao.labapps.sub.example.com/ui/vault/auth/oidc/oidc/callback" \
     token_policies=default \
     token_ttl=15m \
     token_max_ttl=30m \
     token_explicit_max_ttl=30m
   ```

### Map a Teleport role to an OpenBao policy

This example gives the existing policy `admin-policy` to everyone with the
Teleport role `editor`. Use the command line or the UI. Each Teleport role
needs its own OpenBao group, because an external group can have only one
alias. `openbao.md` shows a second role mapped to the same policy.

**Command line**

```bash
bao write identity/group \
  name=teleport-editor type=external policies=admin-policy
GROUP_ID=$(bao read -field=id identity/group/name/teleport-editor)
MOUNT_ACCESSOR=$(bao auth list -format=json | jq -er '.["oidc/"].accessor')

# The alias name must match the Teleport role exactly, including case.
bao write identity/group-alias \
  name=editor \
  mount_accessor="$MOUNT_ACCESSOR" \
  canonical_id="$GROUP_ID"
```

**OpenBao UI**

1. Sign in as an administrator. Open **Access**, then **Groups**.
2. Select **Create group**. Set **Name** to `teleport-editor`, **Type** to
   `external` and **Policies** to `admin-policy`. Select **Create**.
3. On the group's page, select **Add alias**.
4. Set **Name** to `editor`, exactly as the role appears in Teleport. For
   **Auth Backend**, choose `oidc/ (oidc)`. Select **Create**.

### Verify access

1. Check both apps appear in the Teleport UI or `tsh apps ls` for a test
   user.
2. Launch OpenBao from Teleport, select OIDC and verify sign-in without
   a second password prompt.
3. Check that the user was added to the group. `member_entity_ids` should
   list one entry. In the UI, look at the group's **Members** tab.

   ```sh
   bao read identity/group/name/teleport-editor
   ```

4. Check both allowed and denied paths with two test users who have
   different roles. Existing OpenBao tokens may remain valid until expiry or
   revocation after a Teleport role change.
5. After a successful persistent setup, enable both services at boot with
   `sudo systemctl enable dex.service teleport-jwt-proxy.service`.

## 7. Troubleshooting

Match what you see during sign-in to the fix.

| What you see | Cause | Fix |
|---|---|---|
| `404` from `/auth` on the OpenBao host | Expected. That listener refuses browser routes. | None needed |
| Forbidden | The App Service host's IP is not in the allowlist | Set `listeners.application.allowed_cidrs` in the proxy config (step 4) |
| Unauthorized | `issuer` or `audiences` does not match the Teleport token | Set `issuer` to the `Cluster` name from `tsh status`, and `audiences` to the exact `uri` of the `dex` app in `teleport.yaml` |
| Bad Request, Unregistered redirect_uri | Dex does not have OpenBao's callback URL | Add the exact URL to `redirectURIs` in `/etc/dex/config.yaml` |
| Service Unavailable | The proxy cannot load Teleport's signing keys | Check `jwks_url` and that the host can reach it |
| Signed in, but no access | The Teleport role is not mapped to a policy | [Check the user's policies](#check-the-signed-in-users-policies), then the group and alias (step 6) |
| **Groups** and **Entities** missing under **Access** in the OpenBao UI | The user's policy does not allow listing them | Add the identity paths shown in `openbao.md` under "Show groups and entities in the UI" |

The proxy config is `/etc/teleport-jwt-proxy/config.yaml`. Restart the
service whose file you changed, then sign in again.

```sh
sudo -u teleport-jwt-proxy /usr/bin/teleport-jwt-proxy --check-config
sudo systemctl restart teleport-jwt-proxy.service
sudo systemctl restart dex.service
```

To see the callback URLs OpenBao allows:

```sh
bao read -field=allowed_redirect_uris auth/oidc/role/teleport
```

To see service logs:

```sh
sudo journalctl -u dex -u teleport-jwt-proxy -n 100 --no-pager
```

### Check the signed-in user's policies

The OpenBao UI has no page that shows your own policies. Use its built-in
console, which works for any signed-in user with the `default` policy. Select
the terminal icon and run:

```text
read -field=identity_policies auth/token/lookup-self
```

This lists the policies that came from your groups. With the example in step 6
it should include `admin-policy`. For the policies set by the login itself,
normally just `default`, run:

```text
read -field=policies auth/token/lookup-self
```

Keep the `-field` option. Without it, the output includes your token.

If the first command says the field is not present, none of your Teleport roles
matched a group that has a policy. Run `tsh status` on your workstation and
compare the `Roles` line with the alias names in OpenBao. They must match
exactly, including case. After fixing a mapping, sign out and sign in again.

## 8. Upgrades and removal

Review Dex database migrations and back up the database before upgrades.
Install a newer RPM with `sudo dnf upgrade ./<new-package>.rpm` using its
actual path. Review the configuration and run the config check. The RPM
does not automatically restart running services. Restart Dex and then
the proxy in a maintenance window. Repeat the tests above.

Final removal with `sudo dnf remove teleport-jwt-proxy` disables and stops
both units on a running system. Service accounts, the external database
and operator-provided TLS material remain. Protect backups and modified
configuration saved as `.rpmsave` files.
