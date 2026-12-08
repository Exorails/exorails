import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { Suspense } from "react";
import { AuthCopy } from "@/components/app/auth-copy";
import { TotpForm } from "@/components/app/auth-forms";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("auth.pages.totp");
  return { title: t("meta") };
}

export default async function TotpPage() {
  const t = await getTranslations("auth.pages.totp");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <Suspense>
        <TotpForm />
      </Suspense>
    </AuthCopy>
  );
}
