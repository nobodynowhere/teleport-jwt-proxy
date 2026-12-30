# OpenBao OIDC setup

First publish both apps on the Teleport App Service using
[`teleport-apps.yaml`](teleport-apps.yaml) as a reference.
In the active `teleport.yml` or `teleport.yaml`, the Dex app needs
`rewrite.jwt_claims: roles` and the OpenBao app should include `dex`
in `required_apps`. Use each app's public hostname in the OIDC settings below.

Run as an authorized OpenBao administrator. Use a new auth mount, or review
existing mounts/configuration before making changes. These commands assume
the standard mount `oidc/`. Replace hostnames and policy/role names with
approved values. The UI and CLI redirects must exactly match those in the Dex
client. For UI-only use, remove the localhost CLI redirect from both sides.

On the OpenBao server, `dex.example.com` must resolve to the adapter's private
TLS listener, not the public Teleport Proxy. If needed, install the adapter
issuer CA into the OpenBao process trust store or use `oidc_discovery_ca_pem`.

```bash
bao auth enable -path=oidc oidc

# Prompt without showing the secret; use the same value as in Dex.
read -r -s -p 'Dex client secret: ' OPENBAO_CLIENT_SECRET
printf '\n'
# Send the secret through stdin, not a command-line argument.
printf '%s' "$OPENBAO_CLIENT_SECRET" | bao write auth/oidc/config \
  oidc_discovery_url=https://dex.example.com \
  oidc_client_id=openbao \
  oidc_client_secret=- \
  default_role=teleport
unset OPENBAO_CLIENT_SECRET

bao write auth/oidc/role/teleport \
  role_type=oidc \
  user_claim=sub \
  groups_claim=groups \
  oidc_scopes=profile,groups \
  allowed_redirect_uris="https://bao.example.com/ui/vault/auth/oidc/oidc/callback,http://localhost:8250/oidc/callback" \
  token_policies=default \
  token_ttl=15m \
  token_max_ttl=30m \
  token_explicit_max_ttl=30m
```

No `bound_audiences` is needed on this OIDC role: OpenBao handles OIDC client
audience verification for the configured client ID. The adapter separately
enforces the Teleport JWT audience. The two audiences have different meanings.

## Example external identity group

Create a policy restricted to specific paths you intend to grant, then
associate an exact Teleport role with that approved policy. This example
uses the illustrative KV v2 mount/path `secret/data/team/+`; change it to
your real mount and authorization requirements.

```bash
bao policy write team-read - <<'POLICY'
path "secret/data/team/+" {
  capabilities = ["read"]
}
POLICY

# jq is used only to retrieve returned IDs; review existing groups first.
GROUP_ID=$(bao write -format=json identity/group \
  name=teleport-team-read type=external policies=team-read | jq -er '.data.id')
MOUNT_ACCESSOR=$(bao auth list -format=json | jq -er '.["oidc/"].accessor')

bao write identity/group-alias \
  name=openbao-readers \
  mount_accessor="$MOUNT_ACCESSOR" \
  canonical_id="$GROUP_ID"
```

Repeat for each approved mapping. Do not grant admin or root to the default
role. Test policy behavior with a non-admin user. You can additionally
restrict the role with `bound_claims` if your authorization model requires a
specific allowed Teleport role/group; if applied, test denial for users
without that group.

If using an internal CA, add the CA PEM when writing the OIDC config:
`oidc_discovery_ca_pem=@/path/to/ca.pem`. Check current OpenBao CLI
reference and your actual installed version before applying these examples.
