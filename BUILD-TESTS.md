# Build and verification record

Release 0.3.0: root Go entry point, Mage, Linux AMD64, CGO disabled.
Pinned Go 1.27.5 toolchain, Mage CLI v1.17.2, and upstream Dex v2.46.1.
The proxy authentication code is unchanged.

Build/verification commands:
- `mage fmt`, `mage verify` (module verification, tests, vet)
- `mage buildDex` (pinned upstream source hash, Go module checksum verification, static cross-compile)
- `mage release` (build both binaries and combined SHA-256 manifest)
- `go version -m bin/teleport-jwt-proxy`, `go version -m bin/dex`
- `bin/teleport-jwt-proxy --version`, `bin/dex version` on Linux AMD64

The Dex distribution embeds the upstream web assets. The configuration uses PostgreSQL;
CGO-dependent SQLite is not supported. Live Teleport/Dex/OpenBao interoperability,
systemd installation on the user's host, and native macOS builds have not been tested.

A local Dex v2.46.1 build (Go 1.27.5, Linux AMD64, CGO disabled) completed successfully.
A standalone Dex smoke test used temporary in-memory storage and the provided authproxy
configuration to perform a PKCE authorization-code grant. Discovery worked, the code
exchange succeeded, and the issued ID token contained the expected two group names and
preferred username. This did not exercise Teleport, the JWT proxy, OpenBao, or PostgreSQL.

Mage formatting, proxy dependency verification, unit tests, and vet passed.
The new Mage BuildDex target downloaded and verified the source archive, built Dex,
verified Go module integrity, collected dependency license notices, and generated a
matching binary checksum. The resulting binary reported Dex v2.46.1, go1.27.5,
linux amd64, and was identified as statically linked.
