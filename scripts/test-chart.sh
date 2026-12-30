#!/bin/sh
# Run from the repository root after mage release or mage helm.
set -eu
chart=${1:?supply the packaged chart path}
work=$(mktemp -d)
trap 'rm -f "$work/proxy.yaml" "$work/error"; rmdir "$work"' EXIT

render() {
    helm template dex "$chart" --kube-version 1.33.0 \
        --set image.repository=localhost/teleport-jwt-proxy \
        --set-file proxyConfig="$work/proxy.yaml" >/dev/null
}

tar -xOf "$chart" teleport-jwt-proxy/examples/proxy.yaml > "$work/proxy.yaml"
render
for listener in application backchannel; do
    for cidrs in '[]' '["0.0.0.0/0"]' '["::/0"]'; do
        tar -xOf "$chart" teleport-jwt-proxy/examples/proxy.yaml |
            sed "/^  $listener:/,/^    tls:/s|^    allowed_cidrs: .*|    allowed_cidrs: $cidrs|" > "$work/proxy.yaml"
        if render 2>"$work/error"; then
            echo "Unexpectedly accepted $listener allowlist $cidrs" >&2
            exit 1
        fi
        grep -q "$listener" "$work/error" || { cat "$work/error" >&2; exit 1; }
    done
done
echo "Helm listener allowlist checks passed"
