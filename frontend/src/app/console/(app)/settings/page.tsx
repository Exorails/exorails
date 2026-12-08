import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { CompanyPanel, type Company } from "@/components/app/company-panel";
import { SettingsPanel } from "@/components/app/settings-panel";
import { WebhooksPanel } from "@/components/app/webhooks-panel";
import { Headline, PixTag } from "@/components/ui/primitives";
import { getSession, serverApi } from "@/lib/server-api";
import type { OrgWebhook } from "@/lib/types";
import { redirect } from "next/navigation";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("settings");
  return { title: t("title") };
}

export type Token = { id: string; name: string; prefix: string; scopes: string[]; lastUsedAt: string | null; createdAt: string };
export type SessionRow = { id: string; current: boolean; ip: string | null; ua: string | null; lastSeenAt: string; createdAt: string };

export default async function SettingsPage({ searchParams }: { searchParams: Promise<{ linked?: string; error?: string }> }) {
  const sp = await searchParams;
  const session = await getSession();
  if (!session) redirect("/login");
  const [tokens, sessions, org] = await Promise.all([
    serverApi<{ tokens: Token[] }>("/v1/tokens").catch(() => ({ tokens: [] as Token[] })),
    serverApi<{ sessions: SessionRow[] }>("/v1/me/sessions").catch(() => ({ sessions: [] as SessionRow[] })),
    serverApi<{ org: Company; role: string }>("/v1/org").catch(() => null),
  ]);
  const isOrgAdmin = !!org && (org.role === "owner" || org.role === "admin");
  const webhooksData = isOrgAdmin
    ? await serverApi<{ webhooks: OrgWebhook[]; availableEvents: string[] }>("/v1/webhooks").catch(() => ({ webhooks: [] as OrgWebhook[], availableEvents: [] as string[] }))
    : null;
  const sudoOK = session.session?.sudoActive ?? false;
  const t = await getTranslations("settings");
  return (
    <>
      <PixTag>{t("eyebrow")}</PixTag>
      <Headline size="28px" className="mt-0.5 font-bold leading-[1.1] tracking-[-0.03em]">
        {t("title")}
      </Headline>
      {org && <CompanyPanel company={org.org} canEdit={org.role === "owner"} />}
      {webhooksData && <WebhooksPanel initial={webhooksData.webhooks} availableEvents={webhooksData.availableEvents} />}
      <SettingsPanel session={session} tokens={tokens.tokens} sessions={sessions.sessions} linked={sp.linked ?? null} error={sp.error ?? null} sudoOK={sudoOK} />
    </>
  );
}
