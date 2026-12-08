import { getRequestConfig } from "next-intl/server";
import { cookies, headers } from "next/headers";
import { fromAcceptLanguage, isLocale, LEGACY_LOCALE_COOKIE, LOCALE_COOKIE, LOCALE_HEADER } from "@/lib/locale";

// The language of a request. On the public site, the address's: src/proxy.ts
// names it in a request header (English at the root, French under /fr). On
// the console, the cookie set by the footer switch or the account settings,
// else the browser's, English otherwise.
export default getRequestConfig(async () => {
  const h = await headers();
  const addressed = h.get(LOCALE_HEADER);
  let locale = fromAcceptLanguage(h.get("accept-language"));
  if (isLocale(addressed)) locale = addressed;
  else {
    const jar = await cookies();
    const chosen = jar.get(LOCALE_COOKIE)?.value ?? jar.get(LEGACY_LOCALE_COOKIE)?.value;
    if (isLocale(chosen)) locale = chosen;
  }
  return { locale, messages: (await import(`../../messages/${locale}.json`)).default, timeZone: "Europe/Paris" };
});
