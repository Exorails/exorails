import { getTranslations } from "next-intl/server";
import { Suspense } from "react";
import { AuthCopy } from "@/components/app/auth-copy";
import { VerifyConsumer } from "./consumer";

export default async function VerifyPage() {
  const t = await getTranslations("auth.pages.verify");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <Suspense>
        <VerifyConsumer />
      </Suspense>
    </AuthCopy>
  );
}
