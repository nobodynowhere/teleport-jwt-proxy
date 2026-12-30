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

## Example using an existing admin policy

This gives the existing OpenBao policy `admin-policy` to everyone with the
Teleport role `editor`. Use it for testing. For ongoing use, prefer a
dedicated Teleport role for OpenBao administrators.

```bash
bao policy read admin-policy

bao write identity/group \
  name=teleport-editor type=external policies=admin-policy
GROUP_ID=$(bao read -field=id identity/group/name/teleport-editor)
MOUNT_ACCESSOR=$(bao auth list -format=json | jq -er '.["oidc/"].accessor')

# The alias name must match the Teleport role exactly, including case.
bao write identity/group-alias \
  name=editor \
  mount_accessor="$MOUNT_ACCESSOR" \
  canonical_id="$GROUP_ID"
```

Sign in through OIDC as a user with the `editor` role, then check the group.
`member_entity_ids` should list that user's entity.

```bash
bao read identity/group/name/teleport-editor
```

### Map a second role to the same policy

This also gives `admin-policy` to the Teleport role `vault-admin`. An OpenBao
external group can have only one alias, so each Teleport role needs its own
group. Adding a second alias to `teleport-editor` does not work.

```bash
bao write identity/group \
  name=teleport-vault-admin type=external policies=admin-policy
GROUP_ID=$(bao read -field=id identity/group/name/teleport-vault-admin)
MOUNT_ACCESSOR=$(bao auth list -format=json | jq -er '.["oidc/"].accessor')

bao write identity/group-alias \
  name=vault-admin \
  mount_accessor="$MOUNT_ACCESSOR" \
  canonical_id="$GROUP_ID"
```

Both roles now lead to the same policy. A user needs only one of them.

| Teleport role (alias name) | OpenBao group | Policy |
|---|---|---|
| `editor` | `teleport-editor` | `admin-policy` |
| `vault-admin` | `teleport-vault-admin` | `admin-policy` |

Repeat these commands with a new group name and alias name for each further
role.

### Map a role in the OpenBao UI

These steps do the same as the commands above, using `vault-admin` as the
example. The labels are from the OpenBao 2.7 source and may differ in other
versions.

1. Sign in as an administrator. Open **Access**, then **Groups**.
2. Select **Create group**. Set **Name** to `teleport-vault-admin`, **Type**
   to `external` and **Policies** to `admin-policy`. Select **Create**.
3. On the group's page, select **Add alias**. The button appears only for an
   external group that has no alias yet.
4. Set **Name** to `vault-admin`, exactly as the role appears in Teleport. For
   **Auth Backend**, choose `oidc/ (oidc)`. Select **Create**.
5. Have a user with that role sign in through OIDC. Then open the group's
   **Members** tab, which should list that user's entity ID.

Repeat for each role with a new group.

### Show groups and entities in the UI

The UI hides pages that your policies do not allow. If **Access** does not show
**Groups** and **Entities**, the policy needs read and list on the identity
paths. `bao policy write` replaces the whole policy, so save the current one
and add to it.

```bash
bao policy read admin-policy > admin-policy.hcl

cat >> admin-policy.hcl <<'POLICY'

# View groups, entities and their aliases.
path "identity/group/*" {
  capabilities = ["read", "list"]
}
path "identity/group-alias/*" {
  capabilities = ["read", "list"]
}
path "identity/entity/*" {
  capabilities = ["read", "list"]
}
path "identity/entity-alias/*" {
  capabilities = ["read", "list"]
}
POLICY
```

Check `admin-policy.hcl`. If it already had any of these paths, keep one block
for each. Then save the policy.

```bash
bao policy write admin-policy admin-policy.hcl
```

Sign out of the UI and sign in again. These paths allow viewing only. Creating
groups and aliases in the UI also needs `create` and `update` on
`identity/group`, `identity/group/*`, `identity/group-alias` and
`identity/group-alias/*`.

### Remove a mapping

Delete that role's group, for example
`bao delete identity/group/name/teleport-editor`. The other role keeps its
access. Tokens already issued stay valid until they expire or are revoked.

## Before wider use

Repeat for each approved mapping. Do not grant admin or root to the default
role. Test policy behavior with a non-admin user. You can additionally
restrict the role with `bound_claims` if your authorization model requires a
specific allowed Teleport role/group; if applied, test denial for users
without that group.

If using an internal CA, add the CA PEM when writing the OIDC config:
`oidc_discovery_ca_pem=@/path/to/ca.pem`. Check current OpenBao CLI
reference and your actual installed version before applying these examples.
