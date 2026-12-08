# Exorails

**Self-hostable MCP Gateway, Encrypted Vault, and Isolated Browser for AI Agents.**

Connect Claude Code, Cursor, Codex, ChatGPT, or any Model Context Protocol (MCP) client to your databases, APIs, email, SaaS tools, private servers, and sandboxed browsers — through a single governed MCP endpoint with envelope encryption, human approvals, output DLP, and OIDC SSO.

> **Source-available under the [Exorails Sustainable Use License](LICENSE.md).**
> Free to self-host and modify for personal and internal business use. Offering Exorails as a hosted/managed SaaS or reselling it requires a commercial license. Looking for managed hosting? Visit **[exorails.net](https://exorails.net)**.

---

## Why Exorails?

AI agents multiply quickly, and handing raw database credentials, API keys, or OAuth tokens to every developer machine or agent config creates a security nightmare. Exorails puts a single auditable control plane between your agents and your tools:

- **One MCP Endpoint per Gateway** — Expose curated sets of built-in connectors, remote MCP servers, and private-network services over Streamable HTTP with OAuth 2.1 (PKCE + Dynamic Client Registration + CIMD), bearer headers, or scoped tokens.
- **AES-256-GCM Envelope Vault** — Credentials, API keys, and OAuth refresh tokens stay encrypted on the server and are never exposed to the LLM or agent host.
- **28+ Built-In Connectors** — PostgreSQL, MySQL, MongoDB, Redis, Elasticsearch, ClickHouse, S3, SSH, Git, HTTP/OpenAPI, **Email (IMAP/SMTP)**, Gmail, Google Calendar, Google Drive, Outlook, Microsoft Calendar, OneDrive, Slack, GitHub, Linear, Jira, Notion, HubSpot, Stripe, Shopify, Sentry, and more — plus any external Streamable HTTP / SSE MCP server.
- **Human-in-the-Loop Tool Approvals** — Require live admin approval before sensitive tools (e.g. `ssh__run`, `imap__send_email`, destructive SQL or SaaS writes) execute. Calls wait in real time while admins approve or deny in the Console.
- **Output DLP (Data Loss Prevention)** — Automatically redact or block secrets, private keys, Luhn-valid credit cards, Mod-97 IBANs, emails, and custom RE2 patterns before tool output reaches an LLM.
- **Audit & Alert Webhooks** — Real-time Slack, Discord, and HMAC-SHA256 signed JSON webhooks for `approval.requested`, `tool.denied`, `dlp.redacted`, `tool.error`, `grant.expired`, and `connect.offline`.
- **Generic OIDC SSO** — Works out of the box with Authentik, Authelia, Pocket ID, Keycloak, Okta, and Microsoft Entra ID (discovery, PKCE S256, JWKS verification).
- **Exorails Connect** — Lightweight outbound WebSocket tunnel (`exorails-connect`) that lets your gateway reach internal databases, APIs, and private MCP servers behind NAT/firewalls without opening inbound ports.
- **Isolated Browser per Gateway** — Sandboxed Chromium containers (`exorails-browserd`) with domain allow/block policies, live noVNC takeover for human login/2FA, and encrypted profile hibernation.
- **Single-Domain Self-Hosting** — Console, REST API, MCP Gateway, and Connect relay behind one Caddy reverse proxy with automatic HTTPS, zero external SaaS dependencies, and optional SMTP or zero-email mode.

---

## Architecture

```text
  MCP Clients (Claude Code, Cursor, Codex, Custom Agents)
                         │
                         ▼  HTTPS (Single Domain via Caddy)
        ┌───────────────────────────────────────────────┐
        │                  Exorails                     │
        │                                               │
        │  /             → Next.js Console & Admin      │
        │  /v1/*         → Go REST API                  │
        │  /e/*          → Go MCP Gateway (Vault + DLP  │
        │                  + Approvals + 28 Connectors) │
        │  /connect/*    → Connect Relay (Private LAN)  │
        │  worker        → Probes, Rollups, Retention   │
        │  browserd      → Isolated Chromium Workers    │
        └──────────┬────────────────────────┬───────────┘
                   │                        │
            PostgreSQL + pgvector         Redis
```

---

## 60-Second Self-Hosted Quickstart

Run the full stack on a single domain (or `http://localhost:8080` locally) using prebuilt multi-arch images (`linux/amd64`, `linux/arm64`) from GitHub Container Registry:

```bash
git clone https://github.com/Exorails/exorails.git
cd exorails/deploy/self-hosted
cp .env.example .env

# Generate required secrets
sed -i "s|REPLACE_WITH_32_BYTE_BASE64_KEY|$(openssl rand -base64 32)|" .env
sed -i "s|REPLACE_WITH_STRONG_PASSWORD|$(openssl rand -hex 24)|" .env
sed -i "s|REPLACE_WITH_RANDOM_SECRET|$(openssl rand -hex 24)|" .env

docker compose up -d
```

Open `http://localhost:8080` and register your first account. On a fresh self-hosted database, the **first registered user** is automatically verified and granted staff/admin access.

Want to build images from source instead of pulling prebuilt images?

```bash
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

For production HTTPS, Generic OIDC SSO, SMTP delivery, BYO OAuth apps, and Isolated Browser workers, read the full **[Self-Hosting Guide](docs/self-hosting.md)**.

---

## Repository Layout

| Path | Description |
| :--- | :--- |
| `backend/` | Go 1.27 workspace: `api`, `gateway`, `worker`, `relay`, `migrate`, `connect` CLI agent, and `browserd` worker |
| `frontend/` | Next.js 16 + React 19 + Tailwind CSS 4 Console and Admin back-office |
| `deploy/self-hosted/` | Single-domain Docker Compose stack (`docker-compose.yml`, `docker-compose.build.yml`, `Caddyfile`, `.env.example`) |
| `deploy/browser/` | Hardened unprivileged Chromium + Openbox + x11vnc container image for Isolated Browser sessions |
| `deploy/connect/` | Systemd unit files and installer script for `exorails-connect` |
| `docs/self-hosting.md` | Production self-hosting, HTTPS, OIDC SSO, SMTP, and governance guide |

---

## Container Images

Published automatically to GitHub Container Registry (`linux/amd64` & `linux/arm64`):

- `ghcr.io/exorails/exorails-backend:latest` (`api`, `gateway`, `worker`, `relay`, `migrate`, `browserd`, `exorails-connect`)
- `ghcr.io/exorails/exorails-frontend:latest` (Next.js standalone console)
- `ghcr.io/exorails/exorails-browser:latest` (Isolated Chromium browser runtime)

---

## Contributing & Security

- See [CONTRIBUTING.md](CONTRIBUTING.md) for local dev setup and PR guidelines.
- All contributors agree to the [CLA](CLA.md).
- Report security issues privately via [SECURITY.md](SECURITY.md) (`security@exorails.net`).

---

## License

Exorails is licensed under the **[Exorails Sustainable Use License](LICENSE.md)**.

- **Permitted**: Self-hosting, modifying, and running Exorails internally for personal or business operations at any scale.
- **Not Permitted Without Commercial License**: Offering Exorails as a hosted/managed service (SaaS/PaaS), reselling, or white-labeling it to third parties.

For managed cloud hosting visit **[exorails.net](https://exorails.net)**, or contact **licensing@exorails.net** for commercial licensing.
