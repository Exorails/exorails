import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { Suspense } from "react";
import { AuthCopy } from "@/components/app/auth-copy";
import { LoginForm } from "@/components/app/auth-forms";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("auth.pages.login");
  return { title: t("meta") };
}

export default async function LoginPage() {
  const t = await getTranslations("auth.pages.login");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <Suspense>
        <LoginForm />
      </Suspense>
    </AuthCopy>
  );
}
