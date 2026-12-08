import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { Suspense } from "react";
import { AuthCopy } from "@/components/app/auth-copy";
import { RegisterForm } from "@/components/app/auth-forms";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("auth.pages.register");
  return { title: t("meta") };
}

export default async function RegisterPage() {
  const t = await getTranslations("auth.pages.register");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <Suspense>
        <RegisterForm />
      </Suspense>
    </AuthCopy>
  );
}
