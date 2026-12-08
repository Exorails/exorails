import { NextRequest, NextResponse } from "next/server";
import { LOCALE_HEADER } from "@/lib/locale";

const GATEWAY_TABS: Record<string, string> = {
  "": "",
  sources: "/tools",
  tools: "/tools",
  instructions: "",
  developers: "/connect",
  credentials: "/credentials",
  secrets: "/credentials",
  access: "/access",
  activity: "/activity",
  calls: "/activity",
  network: "/network",
  skills: "/skills",
};

function legacyConsolePath(path: string, search: URLSearchParams): string | null {
  if (path === "/assistant" || path === "/onboarding") {
    const slug = search.get("a");
    return slug ? `/gateways/${encodeURIComponent(slug)}` : "/gateways";
  }
  const m = path.match(/^\/(assistants|envs)(?:\/([^/]+)(?:\/([^/]+))?)?(?:\/.*)?\/?$/);
  if (!m) return null;
  const [, , slug, tab] = m;
  if (!slug) return "/gateways";
  const to = GATEWAY_TABS[tab ?? ""];
  return `/gateways/${slug}${to ?? ""}`;
}

/**
 * Routes every console path directly to `src/app/console/*` on a single domain.
 * Internal `/console` prefix is never exposed in browser URLs.
 */
export function proxy(req: NextRequest): NextResponse {
  const url = req.nextUrl;
  const path = url.pathname;

  if (path.startsWith("/console")) {
    return NextResponse.redirect(new URL("/", req.url));
  }
  const headers = new Headers(req.headers);
  headers.delete(LOCALE_HEADER);

  const moved = legacyConsolePath(path, url.searchParams);
  if (moved) {
    const to = url.clone();
    to.pathname = moved;
    if (path === "/assistant" || path === "/onboarding") to.searchParams.delete("a");
    return NextResponse.redirect(to, 308);
  }
  const rewritten = url.clone();
  rewritten.pathname = "/console" + (path === "/" ? "" : path);
  const res = NextResponse.rewrite(rewritten, { request: { headers } });
  res.headers.set("x-exorails-site", "app");
  return res;
}

export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon\\.ico|icon\\.png|icon\\.svg|apple-icon\\.png|og\\.png|robots\\.txt|brands/|api/).*)"],
};
