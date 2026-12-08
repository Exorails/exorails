import type { Metadata } from "next";
import { getLocale, getTranslations } from "next-intl/server";
import { GatewayCards, NewGatewayForm } from "@/components/app/gateways";
import type { ToolRef } from "@/components/app/tool-icon";
import { PixelScene } from "@/components/brand/scene";
import { Pix } from "@/components/ui/pix";
import { Headline, Kpi, LinkButton, Panel, PixTag, fmtNum } from "@/components/ui/primitives";
import { serverApi } from "@/lib/server-api";
import type { Tool } from "@/lib/types";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("gateways");
  return { title: t("title") };
}

export type EnvSummary = {
  id: string;
  name: string;
  slug: string;
  createdAt: string;
  suspendedAt: string | null;
  suspendedReason: string | null;
  toolsCount: number;
  secretsCount: number;
  calls30d: number;
  lastCallAt: string | null;
  /** The viewer's own URL, masked; absent on a gateway they may not use. */
  urlMasked?: string;
  tokenPrefix?: string;
  openToAll?: boolean;
  membersCount?: number;
  /** Everyone who may use it, owners and admins included. */
  peopleCount?: number;
};

/** GET /v1/activity (owners and admins): the week across the company's gateways. */
type OrgActivity = { days?: unknown[]; week?: { calls: number; errors: number; envs: number } | null };

// The cards show their tools' logos: one light request per gateway, for the first ones only.
const WITH_LOGOS = 24;

/** The console's home: the company's gateways, and a way to create one. */
export default async function GatewaysPage({ searchParams }: { searchParams: Promise<{ new?: string; fresh?: string }> }) {
  const sp = await searchParams;
  const t = await getTranslations("gateways");
  const locale = await getLocale();
  const [data, org, activity] = await Promise.all([
    serverApi<{ environments: EnvSummary[]; limits: { maxEnvs: number; planName: string } }>("/v1/environments"),
    serverApi<{ role: string; org?: { name?: string } }>("/v1/org").catch(() => null),
    serverApi<OrgActivity>("/v1/activity").catch(() => null),
  ]);
  const admin = !org || org.role !== "member";
  // A member sees the gateways shared with them: the ones the list gives a URL for.
  const envs = admin ? data.environments : data.environments.filter((e) => !!e.urlMasked);
  const openNew = admin && (sp.new === "1" || sp.fresh === "1" || envs.length === 0);
  const tools: Record<string, ToolRef[]> = {};
  await Promise.all(
    envs
      .filter((e) => e.toolsCount > 0)
      .slice(0, WITH_LOGOS)
      .map(async (e) => {
        const res = await serverApi<{ tools: Tool[] }>(`/v1/environments/${e.slug}/tools`).catch(() => null);
        if (res) tools[e.id] = res.tools.map(({ id, alias, label, catalogId }) => ({ id, alias, label, catalogId }));
      }),
  );
  const week = envs.length > 0 ? (activity?.week ?? null) : null;
  return (
    <>
      <div className="flex flex-wrap items-end gap-x-3.5 gap-y-3">
        <div className="min-w-0">
          {org?.org?.name && <PixTag>{org.org.name}</PixTag>}
          <Headline size="28px" className="mt-0.5 font-bold leading-[1.1] tracking-[-0.03em]">
            {t("title")}
          </Headline>
        </div>
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2 sm:ml-auto">
          <span className="text-[13.5px] text-dim">
            {t("count", { count: envs.length })}
            {admin && data.limits.maxEnvs >= 0 ? " " + t("of", { max: data.limits.maxEnvs }) : ""}
          </span>
          {admin && !openNew && (
            <LinkButton href="/gateways?new=1">
              <Pix name="plus" />
              {t("new")}
            </LinkButton>
          )}
        </div>
      </div>
      {week && (
        <Panel size="sm" className="mt-3 flex">
          <div className="flex min-w-0 flex-1 flex-col justify-between gap-5 px-[22px] pb-6 pt-4">
            <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
              <h2 className="px-panel-title">{t("strip.title", { n: activity?.days?.length || 7 })}</h2>
              <span className="text-[13px] text-dim">{t("strip.all")}</span>
            </div>
            <div className="grid gap-y-4 sm:grid-cols-3">
              <Kpi value={fmtNum(week.calls, locale)} label={t("strip.calls")} icon={<Pix name="bolt" />} />
              <Kpi className="sm:border-l-[1.5px] sm:border-dashed sm:border-[color:var(--dash)] sm:pl-[22px]" value={fmtNum(week.errors, locale)} label={t("strip.errors")} icon={<Pix name="warn" className={week.errors > 0 ? "text-bad" : ""} />} />
              <Kpi className="sm:border-l-[1.5px] sm:border-dashed sm:border-[color:var(--dash)] sm:pl-[22px]" value={fmtNum(week.envs, locale)} label={t("strip.active", { n: week.envs })} icon={<Pix name="nGate" />} />
            </div>
          </div>
          <PixelScene name="gateway" className="w-[288px] flex-none self-end max-lg:hidden" />
        </Panel>
      )}
      {envs.length === 0 && (
        <div className="max-w-[640px] pb-2 pt-7">
          <Headline as="h2" size="32px" className="mb-3">
            {admin ? t("firstTitle") : t("noneShared")}
          </Headline>
          <p className="m-0 text-[15px] leading-[1.55] text-text" style={{ textWrap: "pretty" }}>
            {admin ? t("firstBody") : t("noneSharedBody")}
          </p>
        </div>
      )}
      {openNew && <NewGatewayForm canCancel={envs.length > 0} />}
      {envs.length > 0 && <GatewayCards envs={envs} tools={tools} />}
    </>
  );
}
