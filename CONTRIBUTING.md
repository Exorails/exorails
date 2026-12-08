# Contributing to Exorails

Contributions — bug fixes, new MCP connectors, documentation improvements, and
security hardening — are welcome!

## Before Opening a Pull Request

1. Review the [Contributor License Agreement](CLA.md). Submitting a pull
   request indicates your agreement to its terms.
2. For large features or new connectors, open an issue first to align on design
   and scope.
3. Never commit real credentials, tokens, private keys, or internal URLs.

## Local Development Setup

### Prerequisites

- Go 1.27+
- Node.js 22+ and `pnpm` 10+
- Docker (for PostgreSQL with `pgvector` and Redis)

### 1. Start Infrastructure

```bash
docker compose up -d
```

This starts PostgreSQL (`127.0.0.1:55432`), Redis (`127.0.0.1:6379`), and
Mailpit (`http://127.0.0.1:8025`).

### 2. Run the Backend

```bash
cd backend
export DATABASE_URL="postgres://exorails:exorails@127.0.0.1:55432/exorails?sslmode=disable"
export REDIS_URL="redis://127.0.0.1:6379/0"
export VAULT_MASTER_KEY="$(openssl rand -base64 32)"
export SELF_HOSTED=true
export SSRF_ALLOW_PRIVATE=true

go run ./cmd/migrate
go run ./cmd/api      # :4000
go run ./cmd/gateway  # :4100
go run ./cmd/worker
```

### 3. Run the Frontend

```bash
cd frontend
pnpm install
API_URL=http://127.0.0.1:4000 NEXT_PUBLIC_API_URL=http://127.0.0.1:4000 NEXT_PUBLIC_MCP_URL=http://127.0.0.1:4100 pnpm dev
```

## Verification Checks

Run these before submitting a pull request:

```bash
# Backend
cd backend
go build ./...
go vet ./...
TEST_DATABASE_URL="postgres://exorails:exorails@127.0.0.1:55432/exorails?sslmode=disable" go test -p 1 -count=1 ./...

# Frontend
cd frontend
pnpm typecheck
pnpm lint
pnpm build
```

## Coding Conventions

- Keep pull requests focused and small.
- Never log plaintext secrets, OAuth tokens, or unredacted sensitive tool
  outputs.
- All outbound HTTP/TCP connections from connectors and webhooks must pass
  through `internal/netguard` (SSRF protection).
- Add unit or integration tests for new endpoints, connectors, and governance
  rules.
