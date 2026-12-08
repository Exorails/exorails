# Self-Hosting Exorails

Exorails runs on a **single domain** (or `http://localhost:8080`) with zero external SaaS dependencies — no Stripe, no Resend, and no mandatory Google/GitHub OAuth app required.

## 60-Second Quickstart

```bash
cd deploy/self-hosted
cp .env.example .env

# Generate required secrets
sed -i "s|REPLACE_WITH_32_BYTE_BASE64_KEY|$(openssl rand -base64 32)|" .env
sed -i "s|REPLACE_WITH_STRONG_PASSWORD|$(openssl rand -hex 24)|" .env
sed -i "s|REPLACE_WITH_RANDOM_SECRET|$(openssl rand -hex 24)|" .env

docker compose up -d
```

To build images from source instead of pulling prebuilt images from GHCR:

```bash
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

Open `http://localhost:8080` (or `https://your-domain.com`) and register your first account. On an empty self-hosted database (`SELF_HOSTED=true`), the **first registered user** is automatically verified and granted staff/admin access.

> [!IMPORTANT]
> Back up `VAULT_MASTER_KEY` alongside your PostgreSQL backups. Every secret and OAuth token in the database is envelope-encrypted under `VAULT_MASTER_KEY` (AES-256-GCM).

## Single-Domain HTTPS in Production

In `.env`:

```env
SITE_ADDRESS=exorails.company.com
PUBLIC_URL=https://exorails.company.com
HTTP_PORT=80
HTTPS_PORT=443
```

Caddy automatically provisions and renews TLS certificates and routes:
- `/` → Console (Next.js)
- `/v1/*` → REST API (`api:4000`)
- `/e/*`, `/.well-known/oauth-*` → MCP Gateway with SSE streaming (`gateway:4100`)
- `/connect/agent` → Exorails Connect tunnel relay (`relay:4200`)

## Generic OIDC SSO (Authentik, Authelia, Pocket ID, Keycloak, Okta, Entra ID)

Register an OAuth2/OIDC confidential or PKCE client in your identity provider with redirect URI:

```text
https://exorails.company.com/v1/auth/oidc/callback
```

Set in `.env`:

```env
OIDC_ISSUER_URL=https://auth.company.com/application/o/exorails/
OIDC_CLIENT_ID=your-client-id
OIDC_CLIENT_SECRET=your-client-secret
OIDC_DISPLAY_NAME=Authentik
OIDC_SCOPES=openid email profile
```

Restart `api`: the login and register screens automatically display **"Continue with Authentik"**.

## Email Delivery (SMTP) or Zero-Email Mode

- **Zero-email mode (default)**: keep `MAIL_TRANSPORT=log`. New users are auto-verified and inviting teammates in **Team** shows a copyable invite link right in the Console.
- **Standard SMTP**: set `MAIL_TRANSPORT=smtp` with `SMTP_HOST`, `SMTP_PORT` (`587` STARTTLS or `465` TLS), `SMTP_USER`, `SMTP_PASS`, `SMTP_TLS`, and `MAIL_FROM`.

## Connectors Without a Google OAuth App

- **Email (IMAP / SMTP)**: use the built-in **Email (IMAP / SMTP)** connector with a Gmail App Password, OVH Mail, Infomaniak, Fastmail, Proton Bridge, or any IMAP/SMTP server — zero OAuth app review required.
- **Bring Your Own OAuth Apps (optional)**: if you want native Google Workspace (Gmail/Calendar/Drive), Microsoft 365, GitHub, or Slack OAuth flows, enable 2FA on your admin account and configure your own OAuth client credentials in **Admin → OAuth apps** using the redirect URI shown there (`${PUBLIC_URL}/v1/oauth/upstream/callback`).

## Security & Governance Built In

- **Human-in-the-Loop Approvals**: mark sensitive tools (e.g. `ssh__run`, `imap__send_email`, database writes) as requiring admin approval; calls pause in real time and notify admins via Slack/Discord/HMAC webhooks and Console inbox.
- **DLP Output Redaction**: enable DLP per gateway to scrub or block API keys, private keys, Luhn-valid credit cards, Mod-97 IBANs, emails, and custom RE2 patterns before outputs reach an LLM.
- **Audit & Alert Webhooks**: configure Slack, Discord, or HMAC-SHA256 signed JSON webhooks in **Settings** for `approval.requested`, `tool.denied`, `dlp.redacted`, `tool.error`, and `grant.expired`.
