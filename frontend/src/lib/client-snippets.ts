export type ClientId = "claude" | "cursor" | "codex" | "any";

/** How the agent presents the environment token. */
export type ConnectMode = "url" | "header" | "oauth";

const TOKEN_PLACEHOLDER = "k_…";

/**
 * Snippet for one MCP client. `url` is the address the agent connects to: with
 * the token inside for the url mode, the bare endpoint otherwise. `token`
 * (header mode) is the plaintext when known.
 */
export function snippet(client: ClientId, name: string, url: string, mode: ConnectMode = "oauth", token?: string | null): string {
  const bearer = `Bearer ${token || TOKEN_PLACEHOLDER}`;
  const oldClaude = (json: string) => `\n# Claude Code without --transport (older version):\n#   claude mcp add-json ${name} '${json}'`;
  switch (mode) {
    case "header":
      switch (client) {
        case "claude":
          return `claude mcp add --transport http ${name} \\\n  ${url} \\\n  --header "Authorization: ${bearer}"` + oldClaude(`{"type":"http","url":"${url}","headers":{"Authorization":"${bearer}"}}`);
        case "cursor":
          return `// .cursor/mcp.json — same shape for VS Code (.vscode/mcp.json) and Windsurf\n{\n  "mcpServers": {\n    "${name}": {\n      "url": "${url}",\n      "headers": { "Authorization": "${bearer}" }\n    }\n  }\n}`;
        case "codex":
          return `# ~/.codex/config.toml\n[mcp_servers.${name}]\nurl = "${url}"\nhttp_headers = { Authorization = "${bearer}" }`;
        default:
          return `Transport   Streamable HTTP\nURL         ${url}\nHeader      Authorization: ${bearer}\n\n# check from a shell\ncurl -sS ${url} -H "Authorization: ${bearer}" \\\n  -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \\\n  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'`;
      }
    case "oauth":
      switch (client) {
        case "claude":
          return `claude mcp add --transport http ${name} \\\n  ${url}\n# then, inside Claude Code: /mcp → ${name} → Authenticate (opens the browser)` + oldClaude(`{"type":"http","url":"${url}"}`);
        case "cursor":
          return `// .cursor/mcp.json — same shape for VS Code (.vscode/mcp.json) and Windsurf\n{\n  "mcpServers": {\n    "${name}": { "url": "${url}" }\n  }\n}\n// the client opens the browser to sign in on first use`;
        case "codex":
          return `# ~/.codex/config.toml\n[mcp_servers.${name}]\nurl = "${url}"\n# then: codex mcp login ${name}   (opens the browser)`;
        default:
          return `Transport   Streamable HTTP\nURL         ${url}\nAuth        OAuth 2.1 — the client discovers it from the 401 and signs you in`;
      }
    default:
      switch (client) {
        case "claude":
          return `claude mcp add --transport http ${name} \\\n  ${url}` + oldClaude(`{"type":"http","url":"${url}"}`);
        case "cursor":
          return `// .cursor/mcp.json\n{\n  "mcpServers": {\n    "${name}": { "url": "${url}" }\n  }\n}`;
        case "codex":
          return `# ~/.codex/config.toml\n[mcp_servers.${name}]\nurl = "${url}"`;
        default:
          return `Transport   Streamable HTTP\nURL         ${url}\nAuth        none needed, the token is part of the URL`;
      }
  }
}
