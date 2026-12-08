import "server-only";

import { cookies } from "next/headers";
import { API_URL_SERVER, ORG_COOKIE } from "./config";

export type Session = {
  user: { id: string; email: string; name: string; emailVerified: boolean; isStaff: boolean; totpEnabled: boolean; locale: string; createdAt: string; xAdsOptedOut?: boolean };
  orgs: { id: string; name: string; kind: string; planCode: string; planState: string; role: string }[];
  identities: string[];
  session: { totpVerified: boolean; sudoUntil: string | null; sudoActive: boolean } | null;
};

/** Server-side API call forwarding the visitor's session cookie. */
export async function serverApi<T = unknown>(path: string, init: { method?: string; body?: unknown; revalidate?: number } = {}): Promise<T> {
  const jar = await cookies();
  const cookieHeader = jar
    .getAll()
    .map((c) => `${c.name}=${c.value}`)
    .join("; ");
  const org = jar.get(ORG_COOKIE)?.value;
  const res = await fetch(API_URL_SERVER + path, {
    method: init.method ?? "GET",
    headers: {
      "Content-Type": "application/json",
      "X-Requested-With": "exorails",
      ...(cookieHeader ? { Cookie: cookieHeader } : {}),
      ...(org ? { "X-Org-Id": org } : {}),
    },
    body: init.body === undefined ? undefined : JSON.stringify(init.body),
    cache: "no-store",
    next: init.revalidate ? { revalidate: init.revalidate } : undefined,
  });
  if (!res.ok) {
    const err = new Error(`API ${path} → ${res.status}`) as Error & { status: number; body?: unknown };
    err.status = res.status;
    try {
      err.body = await res.json();
    } catch {
      /* no body */
    }
    throw err;
  }
  return (await res.json()) as T;
}

/** Public (cached) API call for marketing pages. */
export async function publicApi<T = unknown>(path: string, revalidate = 60): Promise<T | null> {
  try {
    const res = await fetch(API_URL_SERVER + path, { next: { revalidate } });
    if (!res.ok) return null;
    return (await res.json()) as T;
  } catch {
    return null;
  }
}

/** Returns the session or null when signed out. */
export async function getSession(): Promise<Session | null> {
  try {
    return await serverApi<Session>("/v1/me");
  } catch {
    return null;
  }
}
