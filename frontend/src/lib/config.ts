/** Self-hosted single-domain mode: console lives at `/` and API calls use same-origin paths by default. */
export const SELF_HOSTED = process.env.NEXT_PUBLIC_SELF_HOSTED !== "false";

/** Public URLs (empty in single-domain self-hosted mode so requests use the current origin). */
export const WEB_URL = (process.env.NEXT_PUBLIC_WEB_URL ?? (SELF_HOSTED ? "" : "http://localhost:3000")).replace(/\/$/, "");
export const APP_URL = (process.env.NEXT_PUBLIC_APP_URL ?? (SELF_HOSTED ? "" : "http://localhost:3000")).replace(/\/$/, "");
export const API_URL = (process.env.NEXT_PUBLIC_API_URL ?? (SELF_HOSTED ? "" : "http://localhost:4000")).replace(/\/$/, "");
export const MCP_URL = (process.env.NEXT_PUBLIC_MCP_URL ?? (SELF_HOSTED ? "" : "http://localhost:4100")).replace(/\/$/, "");
/** Server-side base for the API (internal network in Docker). */
export const API_URL_SERVER = (process.env.API_URL ?? (process.env.NEXT_PUBLIC_API_URL || "http://localhost:4000")).replace(/\/$/, "");

export const ORG_COOKIE = "exo_org";

/** Cookie domain (empty for host-only cookies in single-domain self-hosted deployments). */
export const COOKIE_DOMAIN = process.env.NEXT_PUBLIC_COOKIE_DOMAIN ?? "";

export function appLink(path: string): string {
  return APP_URL + path;
}
