# Sign-in with Authentik

Lorehouse signs people in with OpenID Connect. Reading and search never need an account; signing in adds personal
lists, and members of the `admins` group also get Settings.

Checked against Authentik 2026.11.1 in the dev stack (`compose.dev.yaml --profile authentik`).
[`dev/authentik/lorehouse.yaml`](../dev/authentik/lorehouse.yaml) is a working blueprint for the same setup.

## Authentik provider and application

1. **Applications → Providers → Create → OAuth2/OpenID Provider**:
   - Authorization flow: `default-provider-authorization-implicit-consent` (or explicit, if you want a consent screen).
   - Client type: **Confidential**. Note the client ID (e.g. `lorehouse`) and client secret.
   - **Grant types: Authorization code.** Without it, Authentik rejects every sign-in with "The request is otherwise malformed".
   - Redirect URIs, both **Strict**:
     - `https://lorehouse.example.com/auth/callback` (type Authorization);
     - `https://lorehouse.example.com/` (type Logout), where Authentik returns people after they sign out.
   - Signing key: any RSA key, e.g. `authentik Self-signed Certificate`.
   - Scopes: `openid`, `email`, `profile`. Authentik's `profile` mapping includes `groups`.
   - **Logout URI:** `https://lorehouse.example.com/auth/backchannel-logout`, with Logout method **Back-channel**.
     If Authentik can reach Lorehouse directly (e.g. on the same Docker network), the internal
     `http://lorehouse:8080/auth/backchannel-logout` works too.
2. **Applications → Create**, with slug `lorehouse`, using that provider.
   - **Don't bind it to `admins` only**, or regular users can't sign in to bookmark.
3. Create or reuse the `admins` group (or set `ADMIN_GROUP`) and add your admins.

## Lorehouse

```sh
# .env
OIDC_ISSUER_URL=https://authentik.example.com/application/o/lorehouse/
OIDC_CLIENT_ID=lorehouse
OIDC_CLIENT_SECRET_FILE=/run/secrets/oidc_client_secret
```

Put the client secret in the `oidc_client_secret` file next to `compose.yaml`. Keep the issuer's **trailing slash**:
discovery requires an exact match.

## What to expect

- **Signing out** of Lorehouse also signs out of Authentik through its end-session endpoint, then returns to Lorehouse.
- **Signing out at Authentik** (or an admin ending the session there) ends the Lorehouse session too, through
  back-channel logout.
- **Changing groups.** Lorehouse reads groups at sign-in, so removing someone from the admin group applies once their
  Lorehouse session ends: 7 idle days, 30 at most. To apply it now, end their session in Authentik or use "Sign out all
  sessions" in Settings.

## Troubleshooting

- `GET /api/admin/whoami` (as an admin) shows the groups Lorehouse received, the client IP it resolved, and the
  forwarded headers it saw.
- "Sign-in is temporarily unavailable": Lorehouse can't fetch
  `<OIDC_ISSUER_URL>.well-known/openid-configuration`. It retries every minute; the logs say why.
