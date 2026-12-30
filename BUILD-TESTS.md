# Release verification

Use Go 1.27.5 and Mage 1.17.2. The v0.4.0 release bundles pinned Dex
v2.46.1 and targets Linux AMD64. From the project root run

```sh
mage race
mage release
(cd bin && sha256sum -c SHA256SUMS)
(cd dist && sha256sum -c teleport-jwt-proxy-0.4.0*.sha256)
go version -m bin/teleport-jwt-proxy
go version -m bin/dex
```

Both executables should report GOOS linux, GOARCH amd64 and CGO_ENABLED 0.
Use `shasum -a 256` on macOS. Mage verifies modules, tests and vet, checks
the upstream Dex archive hash and module integrity, and collects dependency
licenses. It builds the RPM with nFPM, lints and renders the packaged Helm
chart, builds the shared image from a digest-pinned distroless base and
validates the archive with crane.

## Inspect the packages before deployment

```sh
rpm_file=dist/teleport-jwt-proxy-0.4.0-2.el9.x86_64.rpm
rpm -qplv "$rpm_file"
rpm -qp --scripts "$rpm_file"
rpm -qpc "$rpm_file"
sh scripts/test-chart.sh dist/teleport-jwt-proxy-0.4.0.tgz
helm template dex dist/teleport-jwt-proxy-0.4.0.tgz --kube-version 1.33.0 \
  --set image.repository=localhost/teleport-jwt-proxy \
  --set-file proxyConfig=examples/proxy.yaml
```

Check for both executables, two units, root-owned 0640 configuration
files with the corresponding service groups, and license notices.
The chart should render two ClusterIP Services, an ingress NetworkPolicy,
the proxy ConfigMap and one Deployment. Both containers should reference
the same image. Verify the application and backchannel CIDRs, distinct
service UIDs and restricted volume mounts.

## Target environment tests

Test DNF installation, upgrade with modified config, removal and SELinux
enforcement on a disposable OL9 host. Check that fresh installs start no
services and removal leaves OpenBao intact. For Kubernetes verify image
loading, native sidecar startup, readiness and network controls on a test
cluster. Test the local Dex access restriction before publishing either app.
Run the [end-to-end tests](README.md#6-verify-end-to-end) with real
Teleport assertions, PostgreSQL and OpenBao. The local simulated login
tests do not cover these environments.
