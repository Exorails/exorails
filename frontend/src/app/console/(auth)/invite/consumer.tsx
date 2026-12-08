"use client";

import { useTranslations } from "next-intl";
import { TokenConsumer } from "@/components/app/auth-forms";

const body = (token: string) => ({ token });

export function InviteConsumer() {
  const t = useTranslations("auth.pages.invite");
  return <TokenConsumer endpoint="/v1/invites/accept" body={body} successPath="/gateways?joined=1" title={t("eyebrow")} icon="people" working={t("working")} failed={t("failed")} />;
}
