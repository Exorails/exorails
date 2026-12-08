import { getTranslations } from "next-intl/server";
import { Suspense } from "react";
import { AuthCopy } from "@/components/app/auth-copy";
import { MagicConsumer } from "./consumer";

export default async function MagicPage() {
  const t = await getTranslations("auth.pages.magic");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <Suspense>
        <MagicConsumer />
      </Suspense>
    </AuthCopy>
  );
}
