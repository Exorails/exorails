import { WEB_URL } from "./config";

/**
 * The two languages of the site and the app. On the public site the address
 * decides: English at the root, French under /fr (src/proxy.ts). On the app
 * the choice lives in a cookie shared by both hosts; without one, the
 * browser's language decides, English otherwise. A signed-in person's saved
 * preference is copied into the cookie when they arrive. The same cookie,
 * else the browser, sends a visitor of the public site to their language
 * (lib/language-redirect.ts).
 */
export const LOCALES = ["en", "fr"] as const;
export type Locale = (typeof LOCALES)[number];
export const DEFAULT_LOCALE: Locale = "en";
export const LOCALE_COOKIE = "exorails_lang";
/**
 * The cookie the same choice was kept in before the rename, read only when
 * the new one is absent so a returning visitor keeps their language.
 */
export const LEGACY_LOCALE_COOKIE = "clemali_lang";

export function isLocale(v: unknown): v is Locale {
  return v === "en" || v === "fr";
}

/** The request header src/proxy.ts sets on the public host: the language of the address. */
export const LOCALE_HEADER = "x-exorails-locale";

/** The language the browser prefers among the ones we have (Accept-Language, its q-values), null when it names neither. */
export function acceptedLocale(header: string | null | undefined): Locale | null {
  let best: Locale | null = null;
  let weight = 0;
  for (const part of (header ?? "").split(",")) {
    const [tag, ...params] = part.trim().toLowerCase().split(";");
    const lang = tag.trim().split("-")[0];
    if (!isLocale(lang)) continue;
    const q = params.map((p) => p.trim().match(/^q=([\d.]+)$/)?.[1]).find((v) => v !== undefined);
    const w = q === undefined ? 1 : Number(q);
    if (w > weight) {
      best = lang;
      weight = w;
    }
  }
  return best;
}

/** The language the browser asks for, among the ones we have, English otherwise. */
export function fromAcceptLanguage(header: string | null | undefined): Locale {
  return acceptedLocale(header) ?? DEFAULT_LOCALE;
}

/** The language of a public address and the page it names: "/fr/pricing" is "/pricing" in French. */
export function splitLocalePath(pathname: string): { locale: Locale; path: string } {
  for (const locale of LOCALES) {
    if (locale === DEFAULT_LOCALE) continue;
    if (pathname === `/${locale}` || pathname.startsWith(`/${locale}/`)) return { locale, path: pathname.slice(locale.length + 1) || "/" };
  }
  return { locale: DEFAULT_LOCALE, path: pathname };
}

/**
 * The address of a public page in a language: "/pricing" in English,
 * "/fr/pricing" in French, the query string and the anchor kept. Anything
 * that is not a path of the site (another host, "#how", "mailto:") is
 * returned as given.
 */
export function localePath(href: string, locale: Locale): string {
  if (!href.startsWith("/") || href.startsWith("//")) return href;
  const at = href.search(/[?#]/);
  const { path } = splitLocalePath(at < 0 ? href : href.slice(0, at));
  const rest = at < 0 ? "" : href.slice(at);
  if (locale === DEFAULT_LOCALE) return path + rest;
  return `/${locale}${path === "/" ? "" : path}${rest}`;
}

/** A page of the public site in a person's language, for links from the app: "https://exorails.net/fr/terms". */
export function webLink(path: string, locale: string): string {
  return WEB_URL + localePath(path, isLocale(locale) ? locale : DEFAULT_LOCALE);
}

/** The cookie domain that both hosts share: ".exorails.net" for the public hosts, none in local development. */
function cookieDomain(): string {
  try {
    const host = new URL(WEB_URL).hostname;
    if (host === "localhost" || /^\d+\.\d+\.\d+\.\d+$/.test(host)) return "";
    return "." + host;
  } catch {
    return "";
  }
}

function writeCookie(value: string, maxAge: number) {
  const domain = cookieDomain();
  const secure = typeof location !== "undefined" && location.protocol === "https:" ? "; Secure" : "";
  document.cookie = `${LOCALE_COOKIE}=${value}; path=/; max-age=${maxAge}; SameSite=Lax${domain ? "; domain=" + domain : ""}${secure}`;
}

/** Remembers the language in the browser, for the site and the app alike. */
export function setLocaleCookie(locale: Locale) {
  writeCookie(locale, 31536000);
}

/** Forgets the choice: the browser's language decides again. */
export function clearLocaleCookie() {
  writeCookie("", 0);
}
