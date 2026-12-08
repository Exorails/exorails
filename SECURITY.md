# Security Policy

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues
or pull requests.

Instead, email **security@exorails.net** with:

- A clear description of the vulnerability and its potential impact.
- Step-by-step reproduction instructions or a minimal proof of concept.
- The affected component, commit SHA, or image tag.

We aim to acknowledge reports within 48 hours and coordinate a fix and
responsible disclosure timeline with you.

## Security Architecture Highlights

Exorails is engineered around defense-in-depth for AI agent access:

- **Envelope-Encrypted Vault**: Per-environment Data Encryption Keys (DEKs)
  wrapped under `VAULT_MASTER_KEY` using AES-256-GCM with authenticated AAD
  and zero-downtime key rotation (`VAULT_MASTER_KEY_PREVIOUS`).
- **SSRF Protection**: All upstream MCP calls, connectors, OAuth discovery,
  and outbound webhooks are validated against `internal/netguard` to block
  loopback, link-local, metadata (`169.254.169.254`), and private ranges by
  default.
- **Human-in-the-Loop Approvals**: Sensitive tools pause live execution until
  an admin approves or denies the call from the Console or webhook alert.
- **Output DLP**: Redacts or blocks leaked API keys, private keys, Luhn-valid
  credit card numbers, ISO 7064 Mod-97 IBANs, email addresses, and custom RE2
  patterns before tool results reach an LLM.
- **Isolated Browser Sandboxing**: Each browser session runs inside an
  unprivileged container with domain allow/block policies, human-in-control
  pausing, and encrypted profile hibernation.
- **Auth & RBAC**: Argon2id passwords, TOTP 2FA, sudo re-authentication for
  privileged actions, OAuth 2.1 + PKCE + CIMD/DCR for MCP clients, and generic
  OIDC SSO with JWKS verification.
