# Sign-in with Authelia

Lorehouse signs people in with OpenID Connect. Reading and search never need an account; signing in adds personal
lists, and members of the `admins` group also get Settings.

Checked against Authelia 4.39.28 in the dev stack (`compose.dev.yaml`).

## Authelia client

Add a client to Authelia's `configuration.yml`:

```yaml
identity_providers:
  oidc:
    clients:
      - client_id: lorehouse
        client_name: Lorehouse
        # Hash the secret with: authelia crypto hash generate pbkdf2 --variant sha512 --random
        client_secret: '$pbkdf2-sha512$310000$...'
        public: false
        authorization_policy: one_factor # or two_factor
        consent_mode: implicit
        require_pkce: true
        pkce_challenge_method: S256
        redirect_uris:
          - https://lorehouse.example.com/auth/callback
        scopes: [openid, profile, email, groups]
        response_types: [code]
        grant_types: [authorization_code]
        token_endpoint_auth_method: client_secret_basic
```

- **Let every Lorehouse user through.** Authelia's `access_control` rules for this client must allow everyone who
  should be able to bookmark, not just admins.
- Put admins in the `admins` group (or set `ADMIN_GROUP`). Authelia releases `groups` with the `groups` scope.
  Lorehouse reads groups from both the ID token and UserInfo.

## Lorehouse

```sh
# .env
OIDC_ISSUER_URL=https://auth.example.com
OIDC_CLIENT_ID=lorehouse
OIDC_CLIENT_SECRET_FILE=/run/secrets/oidc_client_secret
```

Put the plain client secret in the `oidc_client_secret` file next to `compose.yaml`. `OIDC_ISSUER_URL` must match
Authelia's issuer exactly: its `authelia_url`, with no trailing slash.

## What to expect

- **Admin re-authentication.** Settings need an Authelia sign-in from the last 12 hours. Older than that, Lorehouse
  sends the admin back to Authelia with `prompt=login`. Authelia shows a consent screen and then asks for the password
  again. Lorehouse doesn't send `max_age=0`, because Authelia 4.39 then refuses the consent even after a correct password.
- **Signing out** ends the Lorehouse session only. Authelia 4.39 advertises neither an end-session endpoint nor
  back-channel logout, so the Authelia session stays until it expires.
- **Removing access.** A user disabled in Authelia keeps their Lorehouse session for up to 7 idle days (30 days at most).
  Admin access ends within 12 hours. To cut everyone off now, use "Sign out all sessions" in Settings.

## Troubleshooting

- `GET /api/admin/whoami` (as an admin) shows the groups Lorehouse received, the client IP it resolved, and the
  forwarded headers it saw.
- "Sign-in is temporarily unavailable": Lorehouse can't fetch
  `<OIDC_ISSUER_URL>/.well-known/openid-configuration`. It retries every minute; the logs say why.
