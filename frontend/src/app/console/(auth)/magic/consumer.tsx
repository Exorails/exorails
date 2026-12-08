"use client";

import { useTranslations } from "next-intl";
import { TokenConsumer } from "@/components/app/auth-forms";

const body = (token: string) => ({ token });

export function MagicConsumer() {
  const t = useTranslations("auth.pages.magic");
  return <TokenConsumer endpoint="/v1/auth/magic/consume" body={body} successPath="/gateways" title={t("eyebrow")} working={t("working")} failed={t("failed")} />;
}
