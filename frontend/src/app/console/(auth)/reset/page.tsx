import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { Suspense } from "react";
import { AuthCopy } from "@/components/app/auth-copy";
import { ResetForm } from "@/components/app/auth-forms";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("auth.pages.reset");
  return { title: t("meta") };
}

export default async function ResetPage() {
  const t = await getTranslations("auth.pages.reset");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <Suspense>
        <ResetForm />
      </Suspense>
    </AuthCopy>
  );
}
