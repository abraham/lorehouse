# Security

## Reporting a vulnerability

Please report vulnerabilities privately through
[GitHub's private vulnerability reporting](https://github.com/abraham/lorehouse/security/advisories/new), not in a
public issue. Include the version, how to reproduce it, and what an attacker gains.

Fixes go into the latest release only; upgrade to get them.

## Security model

Lorehouse is meant for a homelab, behind a reverse proxy that serves HTTPS.

- **Reading is anonymous.** Anyone who can reach Lorehouse can read and search the library, through the website, the
  API and the MCP server at `/mcp`. If it's exposed to the internet, consider turning MCP off in Settings.
- **Accounts come from your OIDC provider** (authorization code flow with PKCE). Sessions are server-side, in
  `Secure`, `HttpOnly`, `SameSite=Lax` cookies. Writes need a CSRF token and a same-origin `Origin`.
- **Settings need the `admins` group**, as of the user's last sign-in to Lorehouse: removing someone from the group takes
  effect when their session ends (7 idle days, 30 at most, or "Sign out all sessions" in Settings). Admin actions go to an audit trail. Admins see
  only totals, never anyone's bookmarks or history.
- **ZIM content is untrusted.** Articles are sanitized on the server before the reader shows them. The original view
  runs in a sandbox (no same-origin access), and kiwix-serve listens only inside the container, behind an allowlisting
  proxy. The app's Content Security Policy allows no inline scripts or styles, and loads them only from the app's own
  build, never from ZIM files served on the same origin.
- **Every request is rate limited per client IP**, with tighter limits on search, articles and sign-in (see
  [the API docs](docs/api.md#rate-limits)). `X-Forwarded-For` is trusted only from `TRUSTED_PROXIES`.
- **The container** is distroless with no shell, runs as a non-root user, and in the provided `compose.yaml` has a
  read-only root file system, no capabilities and `no-new-privileges`. Metrics are off unless `METRICS_ADDR` is set,
  and then on a separate listener.
- **Releases** carry SBOM and provenance attestations. CI runs `govulncheck`, and Dependabot keeps dependencies
  current.
