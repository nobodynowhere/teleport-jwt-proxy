# Teleport JWT Proxy — v0.3.0

A small standalone Go service that turns verified Teleport Application Access
assertions into trusted identity headers for upstream Dex's `authproxy`
connector. Dex remains the OpenID Connect (OIDC) provider; OpenBao remains a
normal OIDC client. No OpenBao or Dex fork is required.

**Target:** Linux AMD64, native systemd first. The included proxy and Dex binaries are statically
linked and do not require Go on the destination host. The bundled artifacts
are a working implementation plus deployment examples, not a certified
production integration. Dex v2.46.1 is bundled as a separate upstream binary. Teleport, OpenBao, and PostgreSQL remain separate dependencies.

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

## Package layout

```text
bin/teleport-jwt-proxy         # precompiled Linux AMD64
bin/dex                       # upstream Dex v2.46.1, Linux AMD64
bin/SHA256SUMS                 # checksums for both release binaries
bin/dex-licenses/              # Dex and linked dependency license notices
main.go                       # Go CLI entry point (root package)
magefile.go                   # Mage build / verification / release targets
mage_dex.go                    # pinned Dex source download and build
internal/bridge/              # config, JWT/JWKS, reverse proxy, metrics, tests
examples/proxy.yaml
examples/dex.yaml
examples/teleport-apps.yaml
examples/openbao.md
deploy/systemd/*.service
scripts/install.sh
Dockerfile                    # optional second-stage sidecar image
go.mod / go.sum
```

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

## 2. Install on the Linux Dex host

```sh
cd teleport-jwt-proxy
sudo ./scripts/install.sh
```

This installs both binaries into /usr/local/bin, creates dedicated non-login
users, places root-owned example configs and units, and reloads systemd.
Existing configs and unit files are kept. It does not start anything, edit
firewall rules or touch hosts files. No Go, Mage, internet access, or extra
Dex web assets are needed on the destination server; PostgreSQL and TLS
still need to be configured. Review existing Dex database migrations before
replacing an already deployed Dex release.

The pinned upstream Dex v2.46.1 build uses Go 1.27.5, Linux AMD64, CGO disabled.
The release archive contains the original Dex web assets embedded in its
binary. PostgreSQL remains the supported persistent database for this bundle;
CGO-dependent SQLite is not supported. See
[Dex v2.46.1 upstream release](https://github.com/dexidp/dex/releases/tag/v2.46.1).
No custom Dex connector or source-code modifications are used.

Edit `/etc/dex/config.yaml` and `/etc/teleport-jwt-proxy/config.yaml`. Use
actual cluster name, audience, names, ports, source IPs and credentials.
The example uses your own dedicated PostgreSQL database rather than
ephemeral storage. Give its dedicated owner sufficient schema privileges for
Dex migrations. A Postgres CA and verifiable server hostname are required by
the sample. Do not use a shared application database. Keep Dex's config
root:dex 0640. Generate the OAuth client secret using, for example,
`openssl rand -hex 32` in a secure terminal; never commit it.

### TLS

Provide a private-key/certificate pair for each adapter TLS listener.
The example uses one certificate valid for **both** `dex-origin.example.com`
and `dex.example.com`. Teleport verifies the former name, OpenBao verifies
the latter. Trust the issuing CA on each connecting host. Teleport's public
TLS certificate must separately cover its app names as used by browser clients.

```sh
sudo install -o root -g teleport-jwt-proxy -m 0640 fullchain.pem /etc/teleport-jwt-proxy/tls/fullchain.pem
sudo install -o root -g teleport-jwt-proxy -m 0640 privkey.pem /etc/teleport-jwt-proxy/tls/privkey.pem
sudo -u teleport-jwt-proxy /usr/local/bin/teleport-jwt-proxy --check-config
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
| `mage release` | Verify, build both Linux AMD64 binaries, write checksums and package in `dist/` |
| `mage clean` | Remove build and release outputs |

Dex stays in a separate upstream Go module; no Dex dependencies are added to
the proxy's go.mod. Mage fetches the versioned source archive from GitHub,
checks its pinned SHA-256, extracts it into a temporary build directory,
and builds it with Go 1.27.5 and the upstream go.sum. The build host needs
access to GitHub and Go's module proxy (or a configured module mirror).
The proxy and Dex are both pure-Go cross-compiles, so no Linux cross-C
compiler is needed on macOS. SQLite is not supported in the CGO-disabled
Dex build.

The native build is deliberately separate from the Linux distribution binary
to avoid accidentally installing or packaging an ARM64/macOS binary.
To create the systemd installation bundle:

```sh
mage race
mage release
(cd bin && sha256sum -c SHA256SUMS)
go version -m bin/teleport-jwt-proxy
go version -m bin/dex
```

On Linux AMD64, you can also run `./bin/teleport-jwt-proxy --version` and
`./bin/dex version`. Standalone build targets write per-binary checksums;
`mage release` creates the combined checksum manifest needed by the installer. The
archive and SHA-256 sidecar are generated under `dist/`. The release follows
the existing installer and Dockerfile paths. The Go runtime version is
embedded in the binary, along with the application release version.

Unit tests use
locally generated signing keys, TLS JWKS, and a simulated Dex upstream
to exercise JWT rejection, header sanitization, access paths and key
rotation. They do not prove live Teleport/Dex/OpenBao interoperability.
The upstream authproxy connector is experimental; its current source
maps group headers, but the connector overview table has historically
lagged behind this implementation. Verify groups in a real issued Dex ID
token and in OpenBao before production rollout. Pin and retest Dex upgrades.

## 9. Kubernetes (secondary, not deployed or tested)

Build the provided Dockerfile for linux/amd64 after `mage buildLinux`. Place the
adapter and Dex containers in the same pod (shared loopback), mount the
configuration and TLS material as read-only volumes, run as distinct
non-root UIDs, set backchannel address to 0.0.0.0:8444, and map Service port
443 to targetPort 8444. Another Service or app origin targets TLS 8443.
Do not expose Dex's 5556 port via a Service. Restrict direct loopback access
to Dex with an appropriate pod/host control; Kubernetes NetworkPolicy alone
does not isolate same-pod loopback. Verify OpenBao's real network peer under
Service SNAT and configure appropriate CIDRs. Use exec probes or a monitor
sharing the pod's loopback for 9091. Do not put other workloads in this pod.
The Dockerfile is a starting point only; systemd is the supported first phase.

## References

- [Teleport app JWT](https://goteleport.com/docs/enroll-resources/application-access/jwt/introduction/)
- [Teleport app access and required apps](https://goteleport.com/docs/enroll-resources/application-access/protect-apps/connecting-apps/)
- [Dex authproxy](https://dexidp.io/docs/connectors/authproxy/)
- [Dex connector implementation](https://github.com/dexidp/dex/blob/master/connector/authproxy/authproxy.go)
- [Dex OAuth2 configuration](https://dexidp.io/docs/configuration/oauth2/)
- [Dex storage](https://dexidp.io/docs/configuration/storage/)
- [OpenBao OIDC authentication](https://openbao.org/docs/auth/jwt/)
