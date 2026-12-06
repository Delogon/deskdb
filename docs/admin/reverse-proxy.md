# Reverse proxies and HTTPS

DeskDB serves plain HTTP on one port (8080 by default). For HTTPS, put a reverse proxy in front, which stays the recommended way when you already run one. If you have none, DeskDB can serve HTTPS itself: see [Without a reverse proxy](#without-a-reverse-proxy). This page shows what the proxy must do and gives examples. Ready-made compose overlays for Caddy, Traefik and Nginx Proxy Manager are described in [INSTALL.md](../INSTALL.md#reverse-proxy-with-https).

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

## Without a reverse proxy

Set `DESKDB_TLS` and DeskDB terminates TLS itself. It is off by default; with a reverse proxy leave it off.

| `DESKDB_TLS` | What happens |
|---|---|
| `off` | Plain HTTP on `DESKDB_ADDR`. TLS, if any, is the proxy's job. |
| `auto` | DeskDB gets a certificate for the host in `DESKDB_PUBLIC_ORIGIN` from an ACME CA (Let's Encrypt unless `DESKDB_TLS_ACME_URL` says otherwise) with the TLS-ALPN-01 challenge, and renews it. Setting `auto` accepts the CA's terms of service. |
| `file` | DeskDB serves the certificate chain in `DESKDB_TLS_CERT_FILE` and the key in `DESKDB_TLS_KEY_FILE` (PEM). It checks both files every 30 seconds and loads them again when they change, so a renewal by certbot or another tool needs no restart. A file that cannot be read keeps the old certificate in use and is logged. |

Both modes need `DESKDB_PUBLIC_ORIGIN=https://name`. In `auto` mode the name must be a public DNS name, not an IP address or `localhost`.

**Ports.** HTTPS is served on `DESKDB_TLS_ADDR` (default `:8443`); the container does not bind a privileged port, so map host port 443 to it. The CA connects to port 443 from the internet to check the name, so it must reach DeskDB (a firewall or router in front must forward it). `DESKDB_ADDR` stays a plain HTTP listener: it answers every request with a redirect (308) to the same path on the public origin, except `/healthz` and `/readyz`, which the container's health check uses. The redirect always goes to the configured origin, never to the `Host` the client sent. Responses carry `Strict-Transport-Security` as with any `https` origin.

**Compose.** [`deploy/compose.https.yml`](../../deploy/compose.https.yml) is an overlay for `deploy/compose.yml`:

```sh
export DESKDB_DOMAIN=db.example.org
export DESKDB_PUBLIC_ORIGIN=https://$DESKDB_DOMAIN
docker compose -f deploy/compose.yml -f deploy/compose.https.yml up -d
```

For the all-in-one image add `-p 80:8080 -p 443:8443 -e DESKDB_TLS=auto -e DESKDB_TLS_ADDR=0.0.0.0:8443` to the `docker run` command in [INSTALL.md](../INSTALL.md#all-in-one-image) and use the `https` address as the public origin.

**Where the certificate lives.** In `auto` mode the ACME account key, certificate and private key are kept in `DESKDB_DATA_DIR/tls/acme`, one file each, mode 0600, sealed with the instance secret key (`secret.key`; see [SECURITY.md](../SECURITY.md)). Include the data directory in your volume backups as before; if the key changes, DeskDB simply asks the CA again. Let's Encrypt limits how often a name may get new certificates, so keep the volume.

**Security settings.** TLS 1.2 is the minimum; TLS 1.3 is used when the client supports it. DeskDB does not restrict cipher suites or key exchange groups: Go's defaults apply, which include the hybrid post-quantum group X25519MLKEM768 for clients that offer it. Old clients that only know classical groups still connect. The group each connection negotiated is counted for the post-quantum status panel.

**Proxy headers.** In this mode `X-Forwarded-For`, `X-Forwarded-Proto` and the like are ignored unless `DESKDB_TRUSTED_PROXIES` names the sender, so a client cannot choose its own address in the audit log or rate limits. Put a proxy and `DESKDB_TLS` together only if the proxy forwards to the HTTPS port and is listed there.

**Renewal and alerts.** Certificates are renewed 30 days before they expire. If a certificate is still within 20 days of its end, which means renewals have been failing for ten days, DeskDB raises the alert `tls.certificate_expiring` (critical below 7 days or when there is no certificate at all) and the scorecard row "Built-in HTTPS certificate is valid and renewing" fails. In `file` mode the same alert asks you to replace the files. The usual causes are port 443 not reaching DeskDB, DNS pointing elsewhere, or a CA rate limit; the alert and the row show the last error. Use the staging directory (`DESKDB_TLS_ACME_URL=https://acme-staging-v02.api.letsencrypt.org/directory`) while testing.

**Upgrading from a proxy setup.** Nothing changes until you set `DESKDB_TLS`.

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
| `DESKDB_TLS=auto` and the browser says the certificate is invalid or missing | The CA could not reach port 443, or DNS does not point at this host. The scorecard row and the log (module `tls`) show the CA's error. |
| The scorecard says "Requests really arrive over HTTPS" fails | The proxy does not send `X-Forwarded-Proto: https`, or is not trusted. |
| A request fails after 60 seconds | The proxy's own timeout. Raise it for the realtime path. |

`deskdb doctor` checks the settings that can be checked without a running request.
