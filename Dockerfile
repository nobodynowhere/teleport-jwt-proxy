# Optional equivalent local image after mage buildLinux and mage buildDex.
# mage release builds the archive without a running container engine.
FROM gcr.io/distroless/static-debian12@sha256:52dcfbabb7457ea47c82f6e13af8c8a4a1d9f7b0145142b3ecab20f2b888411d
COPY bin/teleport-jwt-proxy bin/dex /usr/bin/
COPY THIRD_PARTY_LICENSES/ /usr/share/licenses/teleport-jwt-proxy/proxy/
COPY bin/dex-licenses/ /usr/share/licenses/teleport-jwt-proxy/dex/
WORKDIR /
USER 65532:65532
ENTRYPOINT ["/usr/bin/teleport-jwt-proxy"]
