"use client";

import { useLocale } from "next-intl";
import { useRouter } from "next/navigation";
import { useEffect } from "react";
import { isLocale, setLocaleCookie } from "@/lib/locale";

/**
 * Copies a signed-in person's saved language into the browser when it
 * differs from what the page was rendered in, so a preference set on one
 * device follows them to the next.
 */
export function LocaleSync({ locale }: { locale: string }) {
  const current = useLocale();
  const router = useRouter();
  useEffect(() => {
    if (isLocale(locale) && locale !== current) {
      setLocaleCookie(locale);
      router.refresh();
    }
  }, [locale, current, router]);
  return null;
}
