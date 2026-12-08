import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { ActivityPanel, type AuditEntry, type DayCount } from "@/components/app/activity-panel";
import { Headline, PixTag } from "@/components/ui/primitives";
import { serverApi } from "@/lib/server-api";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("activity");
  return { title: t("title") };
}

/**
 * GET /v1/activity: the gateway calls of the last 7 days (week totals and
 * one count per day); the audit log comes from /v1/audit.
 */
type OrgActivity = { days?: DayCount[]; week?: { calls: number; errors: number; envs: number } | null };

export default async function ActivityPage() {
  const [act, audit] = await Promise.all([serverApi<OrgActivity>("/v1/activity").catch(() => ({}) as OrgActivity), serverApi<{ entries: AuditEntry[] }>("/v1/audit?limit=40").catch(() => ({ entries: [] as AuditEntry[] }))]);
  const t = await getTranslations("activity");
  return (
    <>
      <PixTag>{t("eyebrow")}</PixTag>
      <Headline size="28px" className="mt-0.5 font-bold leading-[1.1] tracking-[-0.03em]">
        {t("title")}
      </Headline>
      <ActivityPanel week={act.week ?? null} days={act.days ?? []} audit={audit.entries} />
    </>
  );
}
