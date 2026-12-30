# Run the JWT proxy as a Dex sidecar

This test deployment targets Kubernetes 1.33+ and Linux AMD64. It uses
[a native sidecar](https://kubernetes.io/docs/concepts/workloads/pods/sidecar-containers/)
for the proxy and runs Dex as the main container. Both share pod loopback.
PostgreSQL runs separately. Start with a dedicated namespace and one replica.

| Caller | DNS name in the examples | Private Service | Pod listener |
|---|---|---|---|
| Teleport App Service | `dex-origin.example.com` | `dex-application:8443` | TLS 8443 |
| OpenBao | `dex.example.com` | `dex-backchannel:443` | TLS 8444 |
| Proxy | `127.0.0.1` | None | Dex HTTP 5556 |
| Proxy exec probes | `127.0.0.1` | None | Monitoring HTTP 9091 |

The browser still reaches `https://dex.example.com` through Teleport.
The [main guide](../../README.md) covers application registration, role
mapping and OpenBao setup. No live cluster rollout has been performed.

## 1. Check the trust boundary

* Use a CNI that enforces NetworkPolicy. The chart defaults to the two
  listener allowlists in the proxy YAML. For
  in-cluster callers use a namespace selector and pod selector together in
  the same peer via `applicationPeers` or `backchannelPeers` in a Helm
  values file. Each list replaces the matching policy peers only. Review all
  policies selecting this pod since allowed traffic is additive.
* Verify source addresses at both the CNI and the proxy. NAT can change them.
  Configure the proxy with the observed, trusted TCP peers. Avoid shared
  egress addresses that also carry untrusted traffic. Keep the application
  allowlist populated. The proxy ignores forwarded source headers.
* **Protect port 5556 before deploying.** Dex trusts headers from any
  connection. [NetworkPolicy cannot control loopback](https://kubernetes.io/docs/concepts/services-networking/network-policies/#what-you-can-t-do-with-network-policies-yet).
  Require a platform control that permits connections to loopback TCP 5556
  only from proxy UID 65532, for example a network namespace rule installed
  by a trusted node agent before containers start. Apply it to every new
  pod sandbox. The equivalent nftables output rule inside that namespace is
  `oifname "lo" tcp dport 5556 meta skuid != 65532 reject`. Have the
  platform team verify enforcement with an untrusted UID in a disposable
  test sandbox. The manifests do not install this rule or grant NET_ADMIN.
* Disable workload injection in the namespace. Restrict write access to
  workloads, secrets and configuration, and restrict exec, attach, debug
  containers and port-forwarding. A port-forward can reach pod loopback.
  Treat node and cluster administrators as trusted.
* The policy covers ingress only. If egress is restricted, allow DNS, the
  Teleport JWKS endpoint over HTTPS and the dedicated PostgreSQL server.
  Ensure the nodes can pull the shared image.

## 2. Build and distribute the image

From the source checkout use `mage release` or `mage helm`. Both package
the chart and build one Linux AMD64 image containing both executables.
The chart runs the proxy and Dex with separate commands, UIDs and mounts.
Mage does not publish the image. Copy the chart, image and checksums to
the deployment workstation. Run the following from their directory.
Replace the sample repository with one your nodes can pull from.

```sh
set -eu
chart=teleport-jwt-proxy-0.4.0.tgz
image=teleport-jwt-proxy-0.4.0-linux-amd64.image.tar
repo=registry.example.com/platform/teleport-jwt-proxy
sha256sum -c "$chart.sha256"
sha256sum -c "$image.sha256"
podman load -i "$image"
podman tag localhost/teleport-jwt-proxy:0.4.0 "$repo:0.4.0"
podman push "$repo:0.4.0"
```

On macOS use `shasum -a 256` for verification. With an air-gapped
cluster import the image on every eligible node under the same name
and tag, or use an internal registry. For private registries pass
`imagePullSecrets` as a list of Secret name objects in a values file.
To pin a published digest set `image.digest` to the registry's
`sha256:...` value. The image archive's checksum is a different value.

## 3. Prepare settings outside the source tree

In the same shell, extract the example files from the chart. The
following commands assume a new dedicated test namespace. Review the
kubectl context and platform safeguards first.

```sh
umask 077
NS=teleport-dex-test
WORK=$(mktemp -d)
tar -xOf "$chart" teleport-jwt-proxy/examples/proxy.yaml > "$WORK/proxy.yaml"
tar -xOf "$chart" teleport-jwt-proxy/examples/dex.yaml > "$WORK/dex.yaml"
tar -xzf "$chart" -C "$WORK" --strip-components=1 \
  teleport-jwt-proxy/README.md teleport-jwt-proxy/examples/teleport-apps.yaml \
  teleport-jwt-proxy/deploy/systemd/README.md \
  teleport-jwt-proxy/examples/openbao.md
printf 'Private working directory %s\n' "$WORK"
kubectl config current-context
```

* Edit `$WORK/proxy.yaml`. Set the public issuer, exact Teleport issuer
  and audience, JWKS URL, allowed CIDRs and role mappings. Both CIDR
  lists must be populated. Keep the default paths and loopback addresses.
  The chart sets application and backchannel listeners to 8443 and 8444.
  For a private Teleport CA pass `--set-file teleportCA="$WORK/teleport-ca.pem"`
  to each Helm command. This adds the public CA and its config path.
* Edit `$WORK/dex.yaml`. Keep the same public issuer, loopback HTTP
  listener, connector ID and header names. Provide the OpenBao client
  secret and redirects. Configure [PostgreSQL](../../README.md#choose-dex-storage)
  with `verify-full` and put the CA in `$WORK/postgres-ca.pem`.
* Supply `$WORK/fullchain.pem` and `$WORK/privkey.pem` for both DNS
  names. Follow the [certificate generation steps](../systemd/README.md#generate-and-install-tls-certificates)
  in `$WORK/deploy/systemd/README.md` on a secure workstation. Replace
  the lab SANs with the actual origin and issuer names from your proxy YAML
  (here `dex-origin.example.com` and `dex.example.com`). Use the
  Kubernetes TLS Secret below in place of the RPM file installation.
  Ensure the App Service and OpenBao trust the issuing CA. Keep credentials
  and private keys out of Helm values and the public proxy ConfigMap.

## 4. Install with Helm

Use your secret manager or create the two Secrets directly in the
dedicated namespace. For a temporary in-memory Dex test, replace its
storage block, omit the PostgreSQL CA file from the Secret and add
`--set mountPostgresCA=false` to the Helm commands.

```sh
kubectl create namespace "$NS"
kubectl -n "$NS" create secret tls teleport-jwt-proxy-tls \
  --cert="$WORK/fullchain.pem" --key="$WORK/privkey.pem"
kubectl -n "$NS" create secret generic dex-config \
  --from-file=config.yaml="$WORK/dex.yaml" \
  --from-file=postgres-ca.pem="$WORK/postgres-ca.pem"

helm template dex "$chart" -n "$NS" --kube-version 1.33.0 \
  --set-string image.repository="$repo" --set-file proxyConfig="$WORK/proxy.yaml" \
  > "$WORK/rendered.yaml"
kubectl -n "$NS" apply --dry-run=server -f "$WORK/rendered.yaml"

helm install dex "$chart" -n "$NS" --wait --timeout 5m \
  --set-string image.repository="$repo" --set-file proxyConfig="$WORK/proxy.yaml"
kubectl -n "$NS" get pods,services,endpointslices
```

The release name `dex` produces `dex-application` and `dex-backchannel`.
Startup and liveness use the proxy's loopback health endpoint. Readiness
requires usable JWKS and a TCP connection to Dex. An unavailable database
can prevent Dex from starting. Readiness alone cannot verify OIDC.

## 5. Route traffic and update the Teleport App Service

ClusterIP Services need private connectivity from each caller. For
in-cluster callers use split DNS or pod `hostAliases` to map the origin
hostname to the application Service IP and, on OpenBao only, the public
issuer hostname to the backchannel Service IP. For external callers arrange
private routing or separate source-preserving layer 4 endpoints first.
Retain TLS end to end. Keep the public issuer identical in Dex, discovery
and OpenBao. The audience must match the exact Teleport origin URI.

The bridge chart leaves the Teleport agent configuration unchanged.
Merge `$WORK/examples/teleport-apps.yaml` into the agent's active `teleport.yml`
or `teleport.yaml` using the [Teleport setup steps](../../README.md#4-publish-teleport-apps)
in section 4 of `$WORK/README.md`. If the agent is managed by Helm, apply
the equivalent app settings in that agent's release.

Route the Dex app URI to `dex-application:8443` through the private origin
hostname covered by the TLS certificate. Keep `rewrite.jwt_claims: roles`
on Dex and add `dex` to the existing OpenBao app's `required_apps`.
Only OpenBao should use `dex-backchannel:443`. Verify both apps are
visible to the test user, then [configure OpenBao OIDC](../../examples/openbao.md)
using `$WORK/examples/openbao.md`.

## 6. Test the deployment

1. Confirm both Services have a ready endpoint. Check that the only
   listeners reachable via Services are application 8443 and backchannel 443.
   Verify another pod cannot reach the pod IP on 5556 or 9091.
2. Follow [section 6 of the main guide](../../README.md#6-verify-end-to-end).
   Expect 401 without an assertion from the allowed App Service peer, 404
   on backchannel `/auth`, and successful discovery and keys from OpenBao.
   An unauthorized peer should be blocked by the network or receive 403.
3. Test OIDC in OpenBao with two users who have different roles. Verify
   allowed and denied policy paths, then remove a role and repeat login.
4. Inspect per-container logs with `kubectl -n "$NS" logs deployment/dex -c proxy`
   or `-c dex`. Protect Dex logs as identity data. If startup hangs check
   image tags, TLS files and probe support. For readiness failures check
   JWKS trust, PostgreSQL migrations and the loopback control.

Use `helm upgrade` with the same release name and reviewed values for updates.
Proxy ConfigMap changes trigger a rollout. After rotating Secrets, restart the Deployment
with `kubectl -n "$NS" rollout restart deployment/dex` and
repeat validation. For a Helm rollback inspect
`helm history dex -n "$NS"` and select a compatible revision.
Restore compatible configuration and secrets separately. Review Dex database
migration compatibility before reverting Dex. Remove private working files
according to your secret handling procedures.
