# Optional secondary deployment: build from the Linux AMD64 release bundle (or run mage buildLinux).
# Pin the base image digest in your production build pipeline.
FROM gcr.io/distroless/static-debian12:nonroot
COPY bin/teleport-jwt-proxy /usr/local/bin/teleport-jwt-proxy
USER 65532:65532
EXPOSE 8443 8444 9091
ENTRYPOINT ["/usr/local/bin/teleport-jwt-proxy"]
