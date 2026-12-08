import { getTranslations } from "next-intl/server";
import { Suspense } from "react";
import { redirect } from "next/navigation";
import { AuthCopy } from "@/components/app/auth-copy";
import { getSession } from "@/lib/server-api";
import { InviteConsumer } from "./consumer";

export default async function InvitePage({ searchParams }: { searchParams: Promise<{ token?: string }> }) {
  const { token } = await searchParams;
  const session = await getSession();
  if (!session) {
    redirect(`/login?next=${encodeURIComponent(`/invite?token=${token ?? ""}`)}`);
  }
  const t = await getTranslations("auth.pages.invite");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <Suspense>
        <InviteConsumer />
      </Suspense>
    </AuthCopy>
  );
}
