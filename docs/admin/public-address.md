# A public HTTPS address for your instance

Needed only for apps that run in a vendor's cloud, such as [claude.ai](../agents/claude-ai.md) and [ChatGPT](../agents/chatgpt.md). They call your server from the internet, so it needs a name that resolves from outside, a certificate a public authority issued, and a path in. Everything else (a coding agent on your computer, Open WebUI or LM Studio on your network, the `deskdb mcp` bridge) works on a LAN address with a token and needs none of this.

**If you do not need a hosted app, do not do this, and leave MCP off** unless a local agent needs it. An instance that is reachable from the internet is a bigger target than one that is not, and an endpoint that is off holds nothing and answers 404 ([MCP.md](../MCP.md#turn-it-on)). Turn on OAuth ("Hosted AI apps") only when a hosted app needs it; it is a separate switch, off by default, and it can be switched off again at any time, which ends every connection ([OAUTH.md](../OAUTH.md#turn-it-on)).

## What DeskDB needs from the address

- `DESKDB_PUBLIC_ORIGIN` is the `https://` address, with no path. It is the OAuth issuer, and DeskDB refuses to turn OAuth on with anything else ([OAUTH.md](../OAUTH.md#turn-it-on)).
- The certificate is valid for that name. Self-signed and private-CA certificates do not work, because the vendor's servers do not trust them.
- The vendor can reach `/mcp`, `/.well-known/oauth-protected-resource` and `/.well-known/oauth-authorization-server`, `/oauth/token`, `/oauth/register` and `/oauth/revoke` (the paths in [OAUTH.md](../OAUTH.md#endpoints)). The person's own browser must reach `/oauth/authorize`, the consent page and the web app at the same address, since it is sent there to sign in and approve.
- `/mcp` checks `Origin` and `Host` ([MCP.md](../MCP.md#the-limits)): whatever sits in front must pass the original `Host` header.

## Three ways

| Way | What it takes | What it exposes |
|---|---|---|
| **Built-in HTTPS** (`DESKDB_TLS=auto`) | A public DNS name pointing at your router, ports 80 and 443 forwarded to the host, and `DESKDB_TLS=auto` ([reverse-proxy.md](reverse-proxy.md#without-a-reverse-proxy)). No other software. | The whole DeskDB on the open internet: sign-in page, API, web app. Your router's address is public. Anyone can try to sign in; the login rate limits and the second factor of admins apply. |
| **A reverse proxy** (Caddy, nginx, Traefik) | The same name and forwarded ports, and a proxy you already run or add ([reverse-proxy.md](reverse-proxy.md)). | The same as above, unless the proxy is set to let only some paths through. A proxy may also add its own protections (a firewall rule, a client-address allow-list). DeskDB does not test such restrictions, so check by hand that a hosted app still connects after you add one. |
| **A tunnel service** | An account with a provider that gives you a public name and carries the traffic to your server over an outgoing connection, so no port is opened at home. | Everything the tunnel passes, to the provider as well: the provider ends TLS for its name and can read the traffic, including tokens and record data. Check the provider's terms, and that it passes the `Host` header. |

This page names no product and gives no product steps, because none were checked for this release. Follow the provider's own documentation, then run the checks below.

## Check it

1. From a device that is not on your network (a phone on mobile data), open `https://<your address>/readyz`: it answers 200.
2. `curl -i https://<your address>/mcp` answers 401 with a `WWW-Authenticate` header that names `resource_metadata`. A 404 means MCP or OAuth is off.
3. The scorecard rows "Public address uses HTTPS" and "Requests really arrive over HTTPS" are green.
4. Connect the hosted app with a base that holds nothing private first.

## Keep it small

- Open only the ports you need (443, and 80 for the certificate), nothing else.
- Keep the [security checklist](security-checklist.md) green; its "Before you open it to the network" list applies in full.
- Give a hosted app **Read** on one base, then widen ([guide](../guide/agents.md#connected-apps)). Look at **Account > Connected apps** and **Admin > AI and agents** now and then, and remove what you do not use.
- If you stop using hosted apps, switch off OAuth and MCP, and close the ports again.
