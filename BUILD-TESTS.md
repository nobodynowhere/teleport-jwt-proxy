# Build and verification record

Release 0.2.0; target Linux AMD64 (CGO disabled).
The module requires Go 1.27.5; Mage commands set GOTOOLCHAIN=go1.27.5.
Mage CLI version used: v1.17.2.

This release changes the build workflow and source layout only. The original
main package has moved to the root, with no application logic changes;
the internal packages, deployment configuration and installer are unchanged.

Verification commands:
- `mage fmt`
- `mage verify` (module integrity, unit/HTTP-handler tests and vet).
- `mage race` (native race detector).
- `mage build` (native build).
- `mage buildLinux` (static Linux AMD64 build).
- `mage release` (verified build, package and SHA-256).
- `go version -m bin/teleport-jwt-proxy` (compiler version and build settings).
- `bin/teleport-jwt-proxy --version` (application version).

The tests exercise real signed RSA and ECDSA JWTs, local HTTPS JWKS,
and a simulated Dex upstream. Systemd installation on the user's host,
live Teleport/Dex/OpenBao interoperability, native macOS execution,
and building/running a Kubernetes sidecar remain untested.

Observed result: formatting, dependency verification, tests, vet, race,
native build (Linux AMD64), and Linux distribution build all passed.
The release binary reports v0.2.0 and its embedded toolchain is go1.27.5,
GOOS=linux, GOARCH=amd64, CGO_ENABLED=0. Configuration validation with a
temporary TLS certificate and installer syntax verification also passed.
