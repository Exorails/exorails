"use client";

import { useTranslations } from "next-intl";
import { Field, Select } from "@/components/ui/primitives";
import type { Environment } from "@/lib/types";
import { Notice } from "./notice";

type Policy = Environment["authPolicy"];

/**
 * Environment setting: how agents may present the token. New environments
 * refuse the token in the URL; allowing it is a deliberate, warned choice.
 */
export function AuthPolicySetting({ value, onChange, initial }: { value: Policy; onChange: (v: Policy) => void; initial: Policy }) {
  const t = useTranslations("authPolicy");
  return (
    <div className="grid content-start gap-2">
      <Field label={t("label")} hint={t(`hints.${value}`)} htmlFor="gateway-policy">
        <Select id="gateway-policy" value={value} onChange={(e) => onChange(e.target.value as Policy)}>
          <option value="oauth">{t("options.oauth")}</option>
          <option value="header">{t("options.header")}</option>
          <option value="url">{t("options.url")}</option>
        </Select>
      </Field>
      {value === "url" && (
        <Notice icon="warn" tone="warn">
          <b className="font-semibold">{t("warnTitle")}</b> {t("warnBody")}
        </Notice>
      )}
      {value !== "url" && initial === "url" && (
        <Notice icon="clock">
          {t("leaving")}
        </Notice>
      )}
    </div>
  );
}
