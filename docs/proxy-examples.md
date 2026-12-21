# Reverse proxy examples

Lorehouse listens on plain HTTP port 8080 and expects a reverse proxy in front of it that serves HTTPS. Whatever the
proxy:

- **HTTPS is required.** Session cookies are `Secure` and OIDC providers only accept `https` redirect URIs. Set
  `PUBLIC_URL` to the address users type, such as `https://lorehouse.example.com`. Lorehouse builds every absolute URL
  from it, so the proxy doesn't need to send `X-Forwarded-Proto` or `X-Forwarded-Host`.
- **Send `X-Forwarded-For`, and trust only the proxy.** Rate limits and the audit trail use the client address.
  Lorehouse reads `X-Forwarded-For` only from peers in `TRUSTED_PROXIES`, and takes the right-most address that isn't
  itself a trusted proxy. Set it to the proxy's own address as a `/32`: give the proxy container a fixed IP on the
  Docker network (`ipv4_address`, see `docker network inspect proxy`). Trusting the whole subnet also trusts every
  other container on it, any of which could then set the client address that rate limits and the audit trail use.
- **Don't buffer the event stream.** Settings shows live progress over Server-Sent Events at `/api/admin/events`.
  Lorehouse sends `X-Accel-Buffering: no` and a ping every 15 s, and ends each stream after 2 minutes (the browser
  reconnects at once). So read timeouts of 60 s or more are fine, and a proxy that buffers responses must not
  buffer this one.
- **Health checks are optional.** `/healthz` and `/readyz` are safe to forward but nothing outside needs them; the
  container checks itself over localhost. If the proxy health-checks its backends, point it at `/readyz` (see
  [Health checks](operations.md#health-checks)).
- **Don't cache, compress or rewrite.** Lorehouse sets its own `Cache-Control`, compresses what's worth compressing,
  and sets security headers. Large media under `/kiwix/raw/` streams for up to 30 minutes per request.

To check the setup, sign in as an admin and open `/api/admin/whoami`: it shows the client IP Lorehouse resolved and
the forwarding headers it received. If `client_ip` is the proxy's address, `TRUSTED_PROXIES` doesn't include it.

The examples assume the proxy and Lorehouse share the Docker network `proxy` (`PROXY_NETWORK` in `.env`), so the
proxy reaches it as `lorehouse:8080`.

## Traefik

Add labels to the service in `compose.yaml`. Traefik sends `X-Forwarded-For` and streams events without extra config.

```yaml
services:
  lorehouse:
    labels:
      traefik.enable: 'true'
      traefik.docker.network: proxy
      traefik.http.routers.lorehouse.rule: Host(`lorehouse.example.com`)
      traefik.http.routers.lorehouse.entrypoints: websecure
      traefik.http.routers.lorehouse.tls.certresolver: letsencrypt
      traefik.http.services.lorehouse.loadbalancer.server.port: '8080'
```

`TRUSTED_PROXIES` is Traefik's fixed address on the `proxy` network, as a `/32`. If Traefik is itself behind another
proxy or a load balancer, also
set `forwardedHeaders.trustedIPs` on its entry point, or Traefik replaces the client address with that hop's.

## Caddy

Caddy sends `X-Forwarded-For` and flushes `text/event-stream` responses immediately.

```caddyfile
lorehouse.example.com {
	reverse_proxy lorehouse:8080
}
```

## nginx

```nginx
server {
    listen 443 ssl;
    http2 on;
    server_name lorehouse.example.com;
    # ssl_certificate and ssl_certificate_key as usual

    location / {
        proxy_pass http://lorehouse:8080;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # Live updates in Settings. Lorehouse's X-Accel-Buffering header already
    # turns buffering off; this keeps it off if that header is ever ignored.
    location = /api/admin/events {
        proxy_pass http://lorehouse:8080;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_read_timeout 1h;
    }
}
```

If nginx runs on the host rather than in Docker, publish the port to loopback only (`127.0.0.1:8080:8080`) and proxy
to `http://127.0.0.1:8080`. Connections then reach the container from the Docker bridge gateway, so `TRUSTED_PROXIES`
is that address (for example `172.18.0.1/32`); `whoami` shows it.

## Nginx Proxy Manager

Add a proxy host:

- **Details**: domain `lorehouse.example.com`, scheme `http`, forward hostname `lorehouse`, port `8080`. WebSockets
  support isn't needed.
- **SSL**: request a certificate and turn on **Force SSL**.
- **Advanced** (optional; Lorehouse's `X-Accel-Buffering` header already does this):

  ```nginx
  location = /api/admin/events {
      proxy_pass http://lorehouse:8080;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
      proxy_buffering off;
      proxy_read_timeout 1h;
  }
  ```

NPM sends `X-Forwarded-For`. `TRUSTED_PROXIES` is NPM's fixed address on the network it shares with Lorehouse, as a
`/32`.

## Tailscale Serve

Serve gives the host an HTTPS name on your tailnet (`https://<host>.<tailnet>.ts.net`). It runs in `tailscaled` on the
host, so publish the port to loopback in `compose.yaml`:

```yaml
services:
  lorehouse:
    ports:
      - 127.0.0.1:8080:8080
```

Then:

```sh
tailscale serve --bg http://127.0.0.1:8080
```

Set `PUBLIC_URL` to the `ts.net` address. Serve replaces `X-Forwarded-For` with the tailnet address of the device,
and connections reach the container from the Docker bridge gateway, so `TRUSTED_PROXIES` is that gateway's address
(for example `172.18.0.1/32`). The OIDC provider must accept the `ts.net` redirect URI and be reachable from both
the browser and the container.

## Cloudflare Tunnel

Run `cloudflared` on the `proxy` network and point a public hostname at `http://lorehouse:8080`:

```yaml
services:
  cloudflared:
    image: cloudflare/cloudflared
    command: tunnel --no-autoupdate run
    environment:
      TUNNEL_TOKEN: ${TUNNEL_TOKEN}
    networks: [proxy]
```

Cloudflare sends the visitor's address in `X-Forwarded-For`, and `TRUSTED_PROXIES` is `cloudflared`'s fixed address
on the `proxy` network, as a `/32`.
Cloudflare closes connections that are idle for 100 s; the 15 s ping keeps the event stream open. Cloudflare Access in
front of Lorehouse works, but sign-in to Lorehouse itself still goes through your OIDC provider.
