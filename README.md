# Teleport JWT Proxy — v0.4.0

A small standalone Go service that turns verified Teleport Application Access
assertions into trusted identity headers for upstream Dex's `authproxy`
connector. Dex remains the OpenID Connect (OIDC) provider; OpenBao remains a
normal OIDC client. No OpenBao or Dex fork is required.

Run `mage release` to build both deployment options for Linux AMD64.
The [Oracle Linux 9 RPM](deploy/systemd/README.md) installs both systemd
services with DNF. The [Helm chart and image](deploy/kubernetes/README.md)
run the same two executables in separate containers in one pod.
Each distribution includes unmodified Dex v2.46.1. OpenBao, Teleport and
persistent PostgreSQL remain external. Live interoperability still needs
testing.

## Architecture

```text
Browser -> Teleport Proxy -> Teleport App Service
          |                       |
          |  OpenBao UI           |  Dex protected app
          v                       v
      OpenBao              HTTPS :8443 (JWT required)
          |                       |
          | OIDC discovery,       | verify assertion + map claims
          | keys, code exchange   |
          v                       v
          HTTPS :443 ---------- JWT proxy
           (CIDR / path ACL)       |
                                  v
                          HTTP 127.0.0.1:5556
                                  Dex
```

Two published Teleport apps: `openbao` and `dex`. The `required_apps` option
pre-authenticates the Dex app when a user launches OpenBao from Teleport's UI
(subject to Teleport RBAC). Users select OpenBao's **OIDC** login, then the existing
Teleport session should satisfy the Dex redirect without another password prompt.
This is password-transparent OIDC, not automatic login on the first OpenBao
page load; the normal application-native login action still applies.

OIDC discovery, key retrieval and code exchange are performed directly by
OpenBao, without a browser session or a Teleport assertion. They must reach the
private listener instead of Teleport's public app endpoint. The issuer URL must
be identical for the browser, Dex and OpenBao. Do not use different issuer URLs
for the two paths.

### Ports

| Listener | Port (example) | Permitted access |
|---|---:|---|
| Application | 8443 TLS | Teleport App Service IPs, verified JWT on every request |
| Backchannel | 443 TLS | Explicit OpenBao server IPs/CIDRs, exact OIDC machine endpoints |
| Dex | 5556 HTTP | Loopback only; enforce process-level access control too |
| Health / metrics | 9091 HTTP | Loopback only |

Backchannel permits GET `/.well-known/openid-configuration`, GET `/keys`, POST
`/token`, and optionally GET/POST `/userinfo` (disabled by default).
It cannot forward authorization/login/callback pages. OAuth client Basic auth
and userinfo bearer tokens are preserved here. The application listener denies
token/userinfo endpoints even with a valid Teleport assertion. All inbound
`X-Remote-*`, Teleport assertion, and forwarded identity headers are stripped
before forwarding. The proxy injects mapped headers only on
`/callback/teleport`. No identity is injected on the backchannel.

## Release files

| Artifact under `dist/` | Use |
|---|---|
| `teleport-jwt-proxy-0.4.0-1.el9.x86_64.rpm` | Install both systemd services on OL9 |
| `teleport-jwt-proxy-0.4.0-linux-amd64.image.tar` | Load the shared image into your registry or nodes |
| `teleport-jwt-proxy-0.4.0.tgz` | Install the Helm chart with your non-secret proxy settings and existing Secrets |

Each artifact has a `.sha256` file. Builds do not publish images, sign
artifacts, deploy workloads or modify OpenBao. Use your distribution
pipeline to sign packages and verify provenance.

**Installing alongside OpenBao on one Linux test server?** Start with
[Build, transfer and install on the OpenBao host](deploy/systemd/README.md).
It uses a loopback backchannel for a native, single-node OpenBao service.
The separate-host examples below use a private network instead.

## 1. Plan DNS using hosts files

The example uses these illustrative names and addresses; replace them with
real ones. The issuer has no path prefix.

| Name | Meaning |
|---|---|
| teleport.example.com | Teleport Proxy public address, used for JWKS |
| dex.example.com | Public Dex issuer and Teleport app address |
| dex-origin.example.com | Direct adapter host reached by App Service |
| bao.example.com | OpenBao public Teleport app address |
| openbao-origin.example.com | Direct OpenBao server |

Example host IPs: proxy + Dex 10.10.10.40; Teleport App Service 10.10.10.20;
OpenBao 10.10.10.30; Teleport Proxy 10.10.10.10.

On each **OpenBao server** (or container's own hosts file):
```
10.10.10.40 dex.example.com
```

On the **Teleport App Service** host:
```
10.10.10.40 dex-origin.example.com
10.10.10.30 openbao-origin.example.com
```

On the **adapter** host, if needed:
```
10.10.10.10 teleport.example.com
```

On browser workstations, if DNS is not provided:
```
10.10.10.10 teleport.example.com dex.example.com bao.example.com
```

Also resolve the Postgres host. If OpenBao runs in Kubernetes, modify the
OpenBao pod spec using `hostAliases` or configure cluster DNS; editing the
Kubernetes node's /etc/hosts is not sufficient. Do not overwrite all of
/etc/hosts with these fragments.

## 2. Install on Oracle Linux 9

After transferring the RPM and checksum to an x86_64 server, run the
following from their directory. Review any [existing manual installation](deploy/systemd/README.md)
first. For Helm, follow the [Kubernetes instructions](deploy/kubernetes/README.md).

```sh
rpm_file=teleport-jwt-proxy-0.4.0-1.el9.x86_64.rpm
sha256sum -c "$rpm_file.sha256" && sudo dnf install "./$rpm_file"
```

The single RPM installs both executables in `/usr/bin`, units in
`/usr/lib/systemd/system`, dedicated service accounts, and root-owned
configuration files. Locally edited configuration survives upgrades.
The package leaves both services stopped on first installation. It does
not change DNS, firewall policy, OpenBao or database settings. Dex embeds
its web assets. The target needs no build tools.

Edit `/etc/dex/config.yaml` and `/etc/teleport-jwt-proxy/config.yaml`. Use
actual cluster name, audience, names, ports, source IPs and credentials.
Keep Dex's config root:dex 0640. Generate the OAuth client secret using,
for example, `openssl rand -hex 32` in a secure terminal. Use the same
secret in OpenBao and keep it out of the repository.

### Choose Dex storage

Only Dex needs storage. The JWT proxy is stateless. This setup leaves
OpenBao's storage and Teleport's identity data alone. Dex stores sensitive
OIDC state including signing keys, authorization requests and codes.

**Persistent deployment.** Use the PostgreSQL configuration in
[examples/dex.yaml](examples/dex.yaml). An existing PostgreSQL server is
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

### TLS

Provide a private-key/certificate pair for each adapter TLS listener.
The example uses one certificate valid for **both** `dex-origin.example.com`
and `dex.example.com`. Teleport verifies the former name, OpenBao verifies
the latter. Trust the issuing CA on each connecting host. Teleport's public
TLS certificate must separately cover its app names as used by browser clients.

```sh
sudo install -o root -g teleport-jwt-proxy -m 0640 fullchain.pem /etc/teleport-jwt-proxy/tls/fullchain.pem
sudo install -o root -g teleport-jwt-proxy -m 0640 privkey.pem /etc/teleport-jwt-proxy/tls/privkey.pem
sudo -u teleport-jwt-proxy /usr/bin/teleport-jwt-proxy --check-config
```

Provide the CA for Teleport JWKS in `authentication.jwt.ca_file` if not
trusted by the OS. No insecure TLS verification bypass is implemented.
The local check validates YAML, TLS keypair loading and configured CA files;
it does not perform a network request or verify that the certificate SANs
match your actual names. Restart adapter after changing TLS files or config.

### Critical: protect the Dex upstream

The authproxy connector trusts identity headers. It is **not safe** to
expose Dex's upstream HTTP port, even to other untrusted local processes.
Bind Dex to loopback and enforce a firewall or equivalent process-level
control allowing connections to TCP 5556 only by the adapter's dedicated UID.
The adapter is the sole trusted identity assertion source. Do not put other
workloads on this host that can bypass those controls. Root is a trusted
administrator and can bypass host controls.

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

Validate with `nft -c -f <fragment>` and integrate into persistent firewall
management; do not blindly overwrite other rules. Restrict network 8443 to
Teleport App Service peers and 443 to all OpenBao HA peers at the network
firewall too. Configure the same actual source CIDRs in the proxy; it does
not trust X-Forwarded-For or other source headers. Resolve NAT/egress peer
addresses before deployment. If another process already owns port 443,
choose a dedicated IP/interface or port and update every issuer/OIDC URL
consistently. Use SELinux audit information and proper policy if needed;
do not disable SELinux.

## 3. Start and inspect

```sh
sudo systemctl enable --now dex.service
sudo systemctl enable --now teleport-jwt-proxy.service
sudo systemctl status dex teleport-jwt-proxy
sudo journalctl -u teleport-jwt-proxy -n 100 --no-pager
curl --fail http://127.0.0.1:9091/healthz
curl --fail http://127.0.0.1:9091/readyz
curl --fail http://127.0.0.1:9091/metrics
```

Health is process liveness. Readiness requires a fresh eligible JWKS cache
and a TCP connection to Dex (not a full OAuth transaction). The proxy will
serve fail-closed if no trusted signing keys are available. When refresh
temporarily fails, it may continue to use the last accepted keyset up to
`max_key_age`; reduce this if your key revocation requirements warrant it.

## 4. Publish Teleport apps

Merge `examples/teleport-apps.yaml` into your existing App Service config
(or create equivalent dynamic app resources). It uses static app config
syntax. Grant the appropriate Teleport roles access to both apps. The adapter
uses Teleport's default injected `Teleport-Jwt-Assertion`; no custom JWT
rewrite header needed. In the Dex app, use `jwt_claims: roles` to omit traits.
Confirm the JWT `iss` is the actual Teleport cluster name and its `aud`
matches the registered Dex origin URI, including the port and any trailing
slash. Set JWKS URL to the Teleport Application Access endpoint
`https://<teleport-proxy>/.well-known/jwks.json` (not workload identity JWKS).
Never obtain a real user's token through logs; inspect claims only in an
authorized controlled test, without retaining the raw assertion.

Example claims from a verified JWT:
```json
{"sub":"alice","username":"alice","roles":["openbao-readers","openbao-operators"]}
```
become:
```text
X-Remote-User: alice
X-Remote-User-Id: alice
X-Remote-Group: openbao-readers,openbao-operators
```

Dex derives its own OIDC subject from user ID and connector ID. Keep both
stable across upgrades; do not assume Dex OIDC `sub` is literally the
Teleport username. Dex's authproxy may synthesize email from username and
mark it verified; do not use that as an independently verified email for
authorization. Use `sub` and group aliases instead. No static groups are
configured. Required roles must be present and nonempty; optional filtering
and renaming are available. If an allowlist filters out all required roles,
login fails rather than receiving unintended default access.

## 5. Configure OpenBao

See [examples/openbao.md](examples/openbao.md) for commands. Set the Dex
client secret and OpenBao's OIDC client secret to the same securely generated
value, and configure identical redirect URIs. Use default OIDC role
`teleport`, so users do not need to type a role. Use identity group aliases
to map Teleport roles to approved policies, not arbitrary policy names or
privileged defaults.

The application issues an independent OpenBao token. Neither the adapter nor
Dex can immediately revoke an already-issued OpenBao token if a user logs
out of Teleport or loses a role. Set short OpenBao token TTL/max TTL, verify
role changes and handle token revocation in OpenBao. Dex authproxy offers no
refresh-token flow; no offline access requested. Dex sessions are explicitly
disabled in the supplied unit so a fresh flow must pass Teleport each time.

## 6. Verify end to end

From an allowed OpenBao host:
```sh
curl --fail https://dex.example.com/.well-known/openid-configuration
curl --fail https://dex.example.com/keys
# Must return 404; authorization browser route must not be reachable here.
curl -i https://dex.example.com/auth
```

From an allowed App Service host, direct origin URL without a JWT must
return 401:
```sh
curl -i https://dex-origin.example.com:8443/auth
```

From a disallowed host, both listener CIDR guards should return 403 (or the
network firewall should drop/reject access). From an unprivileged local
account, port 5556 must be unreachable after upstream protection is applied.

From browser:
1. Sign in to Teleport and launch OpenBao through its app.
2. Choose OIDC and sign in (default role `teleport`).
3. Verify the normal OpenBao UI opens without an additional credential prompt.
4. Check the OpenBao identity and policy assignments for a nonprivileged
   Teleport test user. Verify a second user with different roles cannot access
   protected resources. Verify revoked roles on re-login.
5. Test Teleport session expiration and OpenBao TTL separately. Ensure wrong
   audience, missing assertion, untrusted network and direct Dex bypass fail.

CLI via `bao login -method=oidc` remains possible if the CLI can reach the
OpenBao API through an authorized path and opens the browser at the Teleport
Dex app. A headless application should use a suitable workload identity
mechanism, not this browser authentication flow.

## 7. Observability / maintenance

Prometheus endpoint is `http://127.0.0.1:9091/metrics`. Deploy a local scrape
agent (such as Alloy) if your central collector is not on this host. Labels
are bounded to listener/status class and failure category; no JWT claim,
authorization code or identity is used as a metric label or logged by the
adapter. Dex and Teleport have separate logging; set their policies as needed.

The adapter verifies signatures with an established JWT library, validates
issuer, audience, expiration, not-before and issued-at when present,
rejects duplicate JWT claim names and unsafe header values, and accepts
RS256 by default (optionally ES256). JWKS is retrieved over verified HTTPS
only, no redirects, and keys are refreshed periodically with rate-limited
refresh for unknown keys or failed no-kid signatures. A configured local CA
extends the system trust store. It trusts all eligible signing keys from the
configured JWKS endpoint. JWTs are bearer assertions; network restrictions
and TLS reduce replay exposure but do not provide single-use semantics.

## 8. Build and test

Go 1.27.5 is the module's minimum version and the exact toolchain selected by
every Mage target (via `GOTOOLCHAIN=go1.27.5`). Install Go 1.27.5 for the
development host and install the pinned Mage CLI (or use `go run github.com/magefile/mage@v1.17.2 release` without installing Mage):

```sh
go version
go install github.com/magefile/mage@v1.17.2
# Ensure $(go env GOPATH)/bin is on PATH (or your configured GOBIN).
mage -l
```

| Target | Purpose |
|---|---|
| `mage` / `mage build` | Native host build under `bin/GOOS-GOARCH/` |
| `mage buildLinux` | Static Linux AMD64 proxy at `bin/teleport-jwt-proxy` |
| `mage buildDex` | Download and SHA-256-verify pinned Dex source, build `bin/dex` |
| `mage test` | Unit tests |
| `mage race` | Race detector (CGO and C compiler required) |
| `mage vet` | Go static analysis |
| `mage fmt` | Format Go source, including the Mage file |
| `mage verify` | Dependency integrity, tests and vet |
| `mage rpm` | Verify and build the single OL9 RPM |
| `mage helm` | Verify and build the chart and Linux AMD64 image archive |
| `mage release` | Verify and compile once, package both formats and generate checksums |
| `mage release -skipcontainer` | Build the RPM and checksum only, equivalent to `mage rpm` |
| `mage clean` | Remove build and release outputs |

Dex stays in a separate upstream Go module; no Dex dependencies are added to
the proxy's go.mod. Mage fetches the versioned source archive from GitHub,
checks its pinned SHA-256, extracts it into a temporary build directory,
and builds it with Go 1.27.5 and the upstream go.sum. The build host needs
access to GitHub and Go's module proxy (or a configured module mirror).
The proxy and Dex are both pure-Go cross-compiles, so no Linux cross-C
compiler is needed on macOS. SQLite is not supported in the CGO-disabled
Dex build.

The release targets use pinned Go tools via `go run`. The packages
stay outside `go.mod`. Mage uses nFPM v2.49.2, Helm v3.22.2 and crane
v0.20.7. Image builds also require access to the digest-pinned distroless
base at `gcr.io`. They run without a Docker or Podman daemon. The
Dockerfile is available for an equivalent manual build. Keep real configs
and secrets outside the source tree. Only ship reviewed examples.

```sh
mage race
mage release
(cd bin && sha256sum -c SHA256SUMS)
(cd dist && sha256sum -c teleport-jwt-proxy-0.4.0*.sha256)
```

On macOS substitute `shasum -a 256` for `sha256sum`. To skip Helm and
the container build, run `mage release -skipcontainer`. This leaves
existing charts and images in `dist/` untouched.

On Linux AMD64 check Dex with `./bin/dex version`. The proxy accepts
both `-version` and `--version` without a configuration file.

```text
$ ./bin/teleport-jwt-proxy -version
teleport-jwt-proxy Version: v0.4.0
Go Version: go1.27.5
Go OS/ARch:  linux amd64
```

See [release verification](BUILD-TESTS.md).

Unit tests use
locally generated signing keys, TLS JWKS, and a simulated Dex upstream
to exercise JWT rejection, header sanitization, access paths and key
rotation. They do not prove live Teleport/Dex/OpenBao interoperability.
The upstream authproxy connector is experimental; its current source
maps group headers, but the connector overview table has historically
lagged behind this implementation. Verify groups in a real issued Dex ID
token and in OpenBao before production rollout. Pin and retest Dex upgrades.

## 9. Kubernetes with Helm

See the [Kubernetes test deployment](deploy/kubernetes/README.md) for the
image builds, configuration, access controls, rollout and validation steps.
It targets Linux AMD64 nodes on Kubernetes 1.33+ with the JWT proxy as a
native sidecar alongside Dex. Two private Services reach the TLS listeners.
Dex and monitoring stay on pod loopback. The proxy's `--probe=healthz` and
`--probe=readyz` commands run inside its container.

## References

- [Teleport app JWT](https://goteleport.com/docs/enroll-resources/application-access/jwt/introduction/)
- [Teleport app access and required apps](https://goteleport.com/docs/enroll-resources/application-access/protect-apps/connecting-apps/)
- [Dex authproxy](https://dexidp.io/docs/connectors/authproxy/)
- [Dex connector implementation](https://github.com/dexidp/dex/blob/master/connector/authproxy/authproxy.go)
- [Dex OAuth2 configuration](https://dexidp.io/docs/configuration/oauth2/)
- [Dex storage](https://dexidp.io/docs/configuration/storage/)
- [OpenBao OIDC authentication](https://openbao.org/docs/auth/jwt/)
