"use client";

import { useLocale, useTranslations } from "next-intl";
import { useSyncExternalStore } from "react";
import { Field, Lamp, Select } from "@/components/ui/primitives";

const DAY = 86_400_000;
const noop = () => () => {};
const today = () => Math.floor(Date.now() / DAY);

/** Whole days from today until the date; negative when past. */
export function daysUntil(iso: string, todayIndex: number): number {
  return Math.ceil(new Date(iso).getTime() / DAY) - todayIndex;
}

/** Environment setting: lifetime of environment URLs (days; 0 = never). */
export function KeyExpirySetting({ value, onChange, keyExpiresAt }: { value: number; onChange: (v: number) => void; keyExpiresAt: string | null }) {
  const t = useTranslations("keyExpiry");
  const locale = useLocale();
  // Day granularity keeps the snapshot stable across renders.
  const todayIndex = useSyncExternalStore(noop, today, today);
  const days = keyExpiresAt ? daysUntil(keyExpiresAt, todayIndex) : null;
  const soon = days !== null && days < 14;
  const when = keyExpiresAt ? new Date(keyExpiresAt).toLocaleDateString(locale === "fr" ? "fr-FR" : "en-GB", { day: "numeric", month: "long", year: "numeric" }) : "";
  const current = keyExpiresAt ? t("expires", { date: when }) + (days !== null ? (days <= 0 ? t("today") : t("inDays", { days })) : "") : t("never");
  return (
    <Field label={t("label")} hint={t("hint")} htmlFor="gateway-key-ttl">
      <Select id="gateway-key-ttl" value={String(value)} onChange={(e) => onChange(Number(e.target.value))}>
        <option value="30">{t("days", { n: 30 })}</option>
        <option value="90">{t("days", { n: 90 })}</option>
        <option value="180">{t("days", { n: 180 })}</option>
        <option value="365">{t("year")}</option>
        <option value="0">{t("neverOption")}</option>
      </Select>
      <div className={`mt-1.5 flex items-baseline gap-1.5 text-[12.5px] leading-[1.45] ${soon ? "font-medium text-warn" : "text-text"}`}>
        {soon && <Lamp tone="warn" />}
        <span className="min-w-0">{current}</span>
      </div>
    </Field>
  );
}
