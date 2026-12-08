import { getLocale, getTranslations } from "next-intl/server";
import Link from "next/link";
import { Pix } from "@/components/ui/pix";
import { Chip, Headline, Tabs, fmtNum, type TabItem } from "@/components/ui/primitives";
import { serverApi } from "@/lib/server-api";
import type { EnvView } from "@/lib/types";
import { Notice } from "./notice";

const tabs = [
  { key: "overview", path: "", admin: false },
  { key: "tools", path: "/tools", admin: false },
  { key: "credentials", path: "/credentials", admin: false },
  { key: "connect", path: "/connect", admin: false },
  { key: "access", path: "/access", admin: true },
  { key: "activity", path: "/activity", admin: false },
] as const;

// The two tabs opened less often sit after the main ones.
const more = [
  { key: "browser", path: "/browser" },
  { key: "skills", path: "/skills" },
  { key: "network", path: "/network" },
] as const;

const DAY = 86_400_000;

// Rendered on the server: the clock is read once per request.
function daysLeft(iso: string | null | undefined): number | null {
  return iso ? Math.ceil((new Date(iso).getTime() - Date.now()) / DAY) : null;
}

/** The head of every gateway page: name, identifier, status, who it is shared with, the tabs. */
export async function EnvHeader({ view, tab }: { view: EnvView; tab: string }) {
  const t = await getTranslations("envHeader");
  const locale = await getLocale();
  const env = view.environment;
  const base = `/gateways/${env.slug}`;
  // The Access tab lists people: owners and admins only.
  const org = await serverApi<{ role: string }>("/v1/org").catch(() => null);
  const admin = !org || org.role !== "member";
  const expiresIn = daysLeft(view.keyExpiresAt);
  const counts: Partial<Record<(typeof tabs)[number]["key"], number>> = { tools: view.tools.length, credentials: view.secrets.length, access: view.membersCount };
  const items: TabItem[] = [
    ...tabs
      .filter((tb) => admin || !tb.admin)
      .map((tb) => ({
        href: base + tb.path,
        current: tab === tb.key,
        label: (
          <>
            {t(`tabs.${tb.key}`)}
            {typeof counts[tb.key] === "number" && <span className="ml-1.5 font-mono text-[12px] font-normal text-dim">{counts[tb.key]}</span>}
          </>
        ),
      })),
    ...more.map((tb) => ({ href: base + tb.path, current: tab === tb.key, minor: true, label: t(`tabs.${tb.key}`) })),
  ];
  const strong = (c: React.ReactNode) => <b className="font-semibold text-ink">{c}</b>;
  return (
    <>
      <div className="flex items-center gap-2 text-[13px] text-dim">
        <Link href="/gateways" className="text-dim no-underline hover:text-ink">
          {t("gateways")}
        </Link>
        <Pix name="chev" scale={1} />
        <span className="min-w-0 truncate font-mono text-[12.5px] text-ink">{env.slug}</span>
      </div>
      <div className="mt-1.5 flex flex-wrap items-center gap-x-3.5 gap-y-2">
        <Headline size="28px" className="min-w-0 break-words font-bold leading-[1.1] tracking-[-0.03em]">
          {env.name}
        </Headline>
        {env.suspendedAt ? <Chip tone="warn">{t("pausedChip")}</Chip> : <Chip tone="good" live>{t("live")}</Chip>}
        <div className="flex flex-wrap gap-x-2 text-[13.5px] text-dim md:ml-auto">
          {/* Who may use it, as the access rule counts them (owners and admins always may); the Access tab counts its list. */}
          {typeof view.peopleCount === "number" && (
            <>
              <span>{t.rich(env.openToAll ? "peopleWhole" : "people", { n: view.peopleCount, b: strong })}</span>
              <span aria-hidden="true">·</span>
            </>
          )}
          <span>
            {strong(fmtNum(view.calls30d?.total ?? 0, locale))} {t("calls")}
          </span>
        </div>
      </div>
      {env.suspendedAt && (
        <Notice icon="warn" tone="warn" className="mt-3.5">
          {t("paused", { reason: env.suspendedReason ?? t("suspended") })}
        </Notice>
      )}
      {expiresIn !== null && expiresIn < 14 && (
        <Notice icon="clock" className="mt-3.5">
          {t.rich("expires", {
            n: Math.max(0, expiresIn),
            link: (c) => (
              <Link href={`${base}/connect#settings`} className="px-link">
                {c}
              </Link>
            ),
          })}
        </Notice>
      )}
      <Tabs items={items} label={t("tabsLabel")} className="mt-3.5" />
    </>
  );
}
