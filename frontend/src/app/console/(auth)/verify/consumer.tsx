"use client";

import { useTranslations } from "next-intl";
import { TokenConsumer } from "@/components/app/auth-forms";

const body = (token: string) => ({ token });

export function VerifyConsumer() {
  const t = useTranslations("auth.pages.verify");
  return <TokenConsumer endpoint="/v1/auth/verify" body={body} successPath="/gateways?verified=1" title={t("eyebrow")} icon="check" working={t("working")} failed={t("failed")} />;
}
