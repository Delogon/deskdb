# Reverse proxies and HTTPS

DeskDB serves plain HTTP on one port (8080 by default). For HTTPS, put a reverse proxy in front. This page shows what the proxy must do and gives examples. Ready-made compose overlays for Caddy, Traefik and Nginx Proxy Manager are described in [INSTALL.md](../INSTALL.md#reverse-proxy-with-https).

## What every proxy must do

1. **Pass the host and the scheme.** Send `Host`, `X-Forwarded-For` and `X-Forwarded-Proto`.
2. **Allow WebSockets** on `/api/v1/realtime`. Pass the `Upgrade` and `Connection` headers. Without this the page works but does not update live.
3. **Not cap uploads below DeskDB's own limit.** DeskDB limits attachment size itself (`DESKDB_ATTACHMENT_MAX_BYTES`, default 25 MiB). Imports can be up to 25 MiB too.
4. **Keep long requests open for at least 30 seconds.** DeskDB times out a request after 30 seconds. Realtime connections stay open much longer, so use a long read timeout for WebSockets.
5. **Not rewrite the path.** Serve DeskDB at the root of its own host name. A sub-path such as `/deskdb/` is not supported.

On the DeskDB side, set:

| Variable | Value |
|---|---|
| `DESKDB_PUBLIC_ORIGIN` | The `https` address people type, such as `https://db.example.org`. It decides the cookie settings, the allowed WebSocket origin and the links in e-mails. |
| `DESKDB_TRUSTED_PROXIES` | The address or network the proxy connects from, such as `172.18.0.0/16`. `X-Forwarded-*` headers are believed only from there. Do not use `0.0.0.0/0`. |

If the proxy is not trusted, DeskDB sees every request as coming from the proxy. Rate limits then count all people together, and the audit log shows the proxy's address. If the proxy does not send `X-Forwarded-Proto`, the scorecard warns that requests arrive as plain HTTP.

## Caddy

Caddy gets and renews certificates itself and handles WebSockets automatically.

```
db.example.org {
	encode zstd gzip
	request_body {
		max_size 1GB
	}
	reverse_proxy 127.0.0.1:8080
}
```

With Docker Compose use the overlay: `docker compose -f deploy/compose.yml -f deploy/compose.caddy.yml up -d` with `DESKDB_DOMAIN` set.

## nginx

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    http2 on;
    server_name db.example.org;
    # ssl_certificate and ssl_certificate_key: for example from certbot

    client_max_body_size 1g;   # DeskDB enforces the real limits

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host              $host;
        proxy_set_header X-Real-IP         $remote_addr;
        proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade           $http_upgrade;
        proxy_set_header Connection        $connection_upgrade;
        proxy_read_timeout 1h;             # realtime connections stay open
    }
}
```

Set `DESKDB_TRUSTED_PROXIES=127.0.0.1` when nginx runs on the same host.

## Traefik and Nginx Proxy Manager

Use the overlays `deploy/compose.traefik.yml` (needs `DESKDB_DOMAIN` and `ACME_EMAIL`) and `deploy/compose.npm.yml`. In Nginx Proxy Manager, turn **Websockets Support** on for the host.

## Sign-in at the proxy

If the proxy signs people in (Authelia, Authentik, oauth2-proxy), DeskDB can trust the user it names. That is a separate setting with a separate address list, `DESKDB_PROXY_AUTH_NETWORKS`, and the proxy must remove the identity headers from requests it forwards. See [SSO.md](../SSO.md#3-trusted-reverse-proxy).

## Metrics and the proxy

Do not publish `/metrics` through a public proxy. Give it its own address (`DESKDB_METRICS_ADDR`), or require `DESKDB_METRICS_TOKEN`. See [OPERATIONS.md](../OPERATIONS.md).

## When something is wrong

| You see | Likely cause |
|---|---|
| The page loads, but the **Live** indicator says **Reconnecting…** | The proxy does not pass WebSocket upgrades, or `DESKDB_PUBLIC_ORIGIN` differs from the address in the browser. |
| Sign-in works, but you are signed out at once | The browser got a `Secure` cookie over plain HTTP. `DESKDB_PUBLIC_ORIGIN` says `https` but you open the site with `http`. |
| Everybody shares one rate limit, or the audit log shows only one address | The proxy is not in `DESKDB_TRUSTED_PROXIES`. |
| Uploads fail with 413 | The proxy's body size limit is lower than DeskDB's. |
| The scorecard says "Requests really arrive over HTTPS" fails | The proxy does not send `X-Forwarded-Proto: https`, or is not trusted. |
| A request fails after 60 seconds | The proxy's own timeout. Raise it for the realtime path. |

`deskdb doctor` checks the settings that can be checked without a running request.
