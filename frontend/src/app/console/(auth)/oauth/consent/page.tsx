import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { redirect } from "next/navigation";
import { AuthCopy } from "@/components/app/auth-copy";
import { getSession, serverApi } from "@/lib/server-api";
import { ConsentForm } from "./form";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("auth.consent");
  return { title: t("meta") };
}

type Info = { client: { id: string; name: string; kind: string; redirectHost: string }; environments: { id: string; name: string; slug: string; orgId: string; orgName: string }[] };

export default async function ConsentPage({ searchParams }: { searchParams: Promise<Record<string, string | undefined>> }) {
  const sp = await searchParams;
  const session = await getSession();
  if (!session) {
    const qs = new URLSearchParams();
    for (const [k, v] of Object.entries(sp)) if (v) qs.set(k, v);
    redirect(`/login?next=${encodeURIComponent(`/oauth/consent?${qs}`)}`);
  }
  let info: Info | null = null;
  try {
    info = await serverApi<Info>(`/v1/oauth/consent?client_id=${encodeURIComponent(sp.client_id ?? "")}&env=${encodeURIComponent(sp.env ?? "")}&redirect_uri=${encodeURIComponent(sp.redirect_uri ?? "")}`);
  } catch {
    info = null;
  }
  const t = await getTranslations("auth.consent");
  return (
    <AuthCopy title={t("title")} body={t("body")}>
      <ConsentForm params={sp} info={info} />
    </AuthCopy>
  );
}
