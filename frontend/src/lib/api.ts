"use client";

import { API_URL } from "./config";

/** Shape of API errors: { error: { code, message, field?, reason? } } */
export class ApiError extends Error {
  code: string;
  status: number;
  field?: string;
  /** Why, when one code covers several refusals (a folder list: not_found, too_many…). */
  reason?: string;
  constructor(status: number, code: string, message: string, field?: string, reason?: string) {
    super(message);
    this.status = status;
    this.code = code;
    this.field = field;
    this.reason = reason;
  }
}

function orgHeader(): Record<string, string> {
  if (typeof document === "undefined") return {};
  const m = document.cookie.match(/(?:^|; )exo_org=([^;]+)/);
  return m ? { "X-Org-Id": decodeURIComponent(m[1]) } : {};
}

/** The company the page is set to, for a link to the API (a download), which carries no header. */
export function orgParam(): string {
  const h = orgHeader()["X-Org-Id"];
  return h ? `org=${encodeURIComponent(h)}` : "";
}

/** Browser-side API call: cookie session, CSRF header, JSON in and out. */
export async function api<T = unknown>(path: string, init: { method?: string; body?: unknown; signal?: AbortSignal } = {}): Promise<T> {
  const res = await fetch(API_URL + path, {
    method: init.method ?? "GET",
    credentials: "include",
    headers: {
      "Content-Type": "application/json",
      "X-Requested-With": "exorails",
      ...orgHeader(),
    },
    body: init.body === undefined ? undefined : JSON.stringify(init.body),
    signal: init.signal,
  });
  return answer<T>(res);
}

/** Browser-side upload of raw bytes (a voice note): api()'s session and headers, JSON back. */
export async function apiUpload<T = unknown>(path: string, body: Blob, contentType: string, signal?: AbortSignal): Promise<T> {
  const res = await fetch(API_URL + path, {
    method: "POST",
    credentials: "include",
    headers: {
      "Content-Type": contentType,
      "X-Requested-With": "exorails",
      ...orgHeader(),
    },
    body,
    signal,
  });
  return answer<T>(res);
}

/** An API answer as JSON, or its error as an ApiError. */
async function answer<T>(res: Response): Promise<T> {
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string; field?: string; reason?: string } } | null)?.error;
    throw new ApiError(res.status, err?.code ?? "error", err?.message ?? `Request failed (${res.status})`, err?.field, err?.reason);
  }
  return data as T;
}

export function setOrgCookie(orgId: string) {
  document.cookie = `exo_org=${encodeURIComponent(orgId)}; path=/; max-age=${60 * 60 * 24 * 365}; samesite=lax`;
}
