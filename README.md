<p align="center">
  <a href="https://exorails.net">
    <img src="docs/assets/hero.svg" alt="Exorails — Self-hostable MCP Gateway, Encrypted Vault, and Isolated Browser for AI Agents" width="100%" />
  </a>
</p>

<p align="center">
  <a href="https://github.com/Exorails/exorails/actions/workflows/ci.yml"><img src="https://github.com/Exorails/exorails/actions/workflows/ci.yml/badge.svg" alt="CI Status" /></a>
  <a href="https://github.com/Exorails/exorails/actions/workflows/docker.yml"><img src="https://github.com/Exorails/exorails/actions/workflows/docker.yml/badge.svg" alt="Docker Multi-Arch" /></a>
  <a href="LICENSE.md"><img src="https://img.shields.io/badge/License-Sustainable%20Use-0a2fff.svg" alt="Sustainable Use License" /></a>
  <a href="docs/self-hosting.md"><img src="https://img.shields.io/badge/Deploy-Docker%20Compose-2496ed.svg?logo=docker&logoColor=white" alt="Docker Compose" /></a>
  <a href="https://exorails.net"><img src="https://img.shields.io/badge/Managed%20Cloud-exorails.net-15161a.svg" alt="Exorails Cloud" /></a>
</p>

<p align="center">
  <b>Stop pasting database passwords, API keys, and OAuth tokens into every AI agent.</b><br/>
  Give Claude Code, Cursor, Codex, and your team <b>one governed MCP endpoint</b> — with an encrypted Vault, live human approvals, output DLP, private-network tunneling, and isolated browsers.
</p>

<p align="center">
  <a href="#-30-second-quickstart"><b>Self-Host in 30s</b></a> ·
  <a href="docs/self-hosting.md">Self-Hosting Guide</a> ·
  <a href="#-28-built-in-connectors">28+ Connectors</a> ·
  <a href="https://exorails.net">Try Managed Cloud</a> ·
  <a href="SECURITY.md">Security</a>
</p>

---

## See It in Action

<p align="center">
  <img src="docs/assets/demo.svg" alt="Exorails live MCP session trace: OAuth 2.1 SSO, Vault injection, Human Approval, and Output DLP" width="100%" />
</p>

---

## Why Teams Switch to Exorails

| Problem Today | How Exorails Solves It |
| :--- | :--- |
| **Secrets scattered across laptops** in `.cursor/mcp.json` and `.env` files | **AES-256-GCM Envelope Vault** keeps every credential encrypted server-side and injects it only on the wire. |
| **Agents running risky actions unchecked** (emails, SSH, DB writes) | **Human-in-the-Loop Approvals** pause sensitive tool calls in real time until an admin clicks Approve or Deny. |
| **Sensitive data leaking into LLM prompts** (cards, IBANs, tokens) | **Output DLP** redacts or blocks API keys, private keys, Luhn cards, Mod-97 IBANs, emails, and custom RE2 patterns automatically. |
| **20 brittle local MCP processes** to install, update, and auth per user | **28+ Built-In Connectors** + any remote MCP server behind **one Streamable HTTP URL** with OAuth 2.1 (PKCE + CIMD/DCR). |
| **Internal DBs & APIs stuck behind firewalls** | **Exorails Connect** (`exorails-connect`) opens an outbound encrypted tunnel with zero inbound firewall ports. |
| **Agents needing logged-in web apps** without exposing your browser | **Isolated Chromium Browser** per gateway with domain allow/block rules, live human takeover (noVNC), and encrypted profile hibernation. |

---

## ⚡ 30-Second Quickstart

Runs on a **single domain** (or `http://localhost:8080`) via prebuilt multi-arch Docker images (`linux/amd64` & `linux/arm64`) — zero external SaaS accounts required.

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

Open **`http://localhost:8080`** and create your account — on a fresh database, the **first user** is automatically verified and granted Admin access.

<details>
<summary><b>Build from source instead of pulling GHCR images?</b></summary>

```bash
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

</details>

Need production HTTPS (automatic Let's Encrypt via Caddy), **Generic OIDC SSO** (Authentik, Authelia, Pocket ID, Keycloak, Okta, Entra ID), **SMTP email**, or **Isolated Browser workers**? Read the **[Self-Hosting Guide →](docs/self-hosting.md)**.

---

## 🔌 28+ Built-In Connectors

Add any connector in seconds from the Console — plus attach **any external Streamable HTTP or SSE MCP server**.

| Category | Built-In Connectors |
| :--- | :--- |
| **Databases & Search** | PostgreSQL, MySQL, SQL Server (MSSQL), ClickHouse, MongoDB, Redis, Elasticsearch |
| **Infra & APIs** | SSH (with command allow-list), Kubernetes, Prometheus, S3, OpenAPI, REST/HTTP JSON, GraphQL |
| **Email & Workspace** | **Email (IMAP/SMTP)** *(works with App Passwords — zero OAuth app setup)*, Gmail, Google Calendar, Google Drive, Google Sheets, Google Docs, Outlook Mail, Microsoft Calendar, OneDrive, SharePoint |
| **CRM, Ads & Social** | Salesforce, Google Analytics / Ads / Search Console, LinkedIn & Ads, Meta / Facebook / Instagram & Ads, X & Ads |
| **Network & Web** | **Exorails Connect** (private LAN/VPC tunnel), **Isolated Chromium Browser** (sandboxed per gateway), **Skills** (on-demand markdown procedures) |

---

## 🛡️ Enterprise Governance Included Out of the Box

- **Human-in-the-Loop Approvals** — Toggle approval per tool; pending calls stream to `/approvals` and trigger instant webhook alerts.
- **Output DLP Engine** — `redact` or `block` mode per gateway for secrets, Luhn credit cards, ISO 7064 Mod-97 IBANs, emails, and custom regexes.
- **Real-Time Audit & Alert Webhooks** — Native **Slack**, **Discord**, and **HMAC-SHA256 JSON** delivery for `approval.requested`, `tool.denied`, `dlp.redacted`, `tool.error`, `grant.expired`, and `connect.offline`.
- **Generic OIDC SSO & Per-User Connections** — Standard OIDC discovery + PKCE + JWKS, org RBAC (`owner` / `admin` / `member`), TOTP 2FA, and personal vs. shared OAuth grants.
- **SSRF Protection Everywhere** — Every connector, OAuth discovery call, and webhook is guarded against loopback, link-local, and cloud metadata IPs (`169.254.169.254`).

---

## Self-Hosted vs. Exorails Cloud

| | **Self-Hosted (This Repo)** | **[Exorails Cloud](https://exorails.net)** |
| :--- | :---: | :---: |
| MCP Gateway, Vault, 28+ Connectors, Skills | ✅ | ✅ |
| Human Approvals, Output DLP, Audit Webhooks | ✅ | ✅ |
| Generic OIDC SSO, Exorails Connect, Isolated Browser | ✅ | ✅ |
| Unlimited gateways, calls & seats on your hardware | ✅ | Plan-based |
| Pre-verified Google / Microsoft / SaaS OAuth apps | Bring your own (or IMAP) | ✅ Zero setup |
| Managed infrastructure, backups, HA & dedicated support | You manage | ✅ Fully managed |

---

## License

Exorails is source-available under the **[Exorails Sustainable Use License](LICENSE.md)**.

- **Free & Permitted:** Self-host, modify, and run Exorails internally for personal or business operations at any scale.
- **Commercial License Required:** Offering Exorails to third parties as a hosted/managed SaaS, reselling, or white-labeling.

Interested in commercial licensing or enterprise support? Reach out at **licensing@exorails.net** or try managed hosting at **[exorails.net](https://exorails.net)**.

---

<p align="center">
  <a href="CONTRIBUTING.md">Contributing</a> ·
  <a href="CLA.md">CLA</a> ·
  <a href="SECURITY.md">Security Policy</a> ·
  <a href="docs/self-hosting.md">Self-Hosting Guide</a>
</p>
