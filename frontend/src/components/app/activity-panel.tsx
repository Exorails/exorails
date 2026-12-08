import { useLocale, useTranslations } from "next-intl";
import { Pix } from "@/components/ui/pix";
import { Lamp, Panel, PanelHead, fmtNum } from "@/components/ui/primitives";
import type { PixName } from "@/lib/pixels";

export type DayCount = { day: string; n: number };
export type AuditEntry = { id: number; actorId: string | null; actorName?: string | null; actorEmail?: string | null; action: string; targetType: string; targetId: string; meta: Record<string, unknown> | null; ts: string };

type T = ReturnType<typeof useTranslations<"activity">>;

function when(t: T, iso: string, locale: string): string {
  const d = new Date(iso);
  const today = new Date();
  const tag = locale === "fr" ? "fr-FR" : "en-GB";
  if (d.toDateString() === today.toDateString()) return t("today", { time: d.toLocaleTimeString(tag, { hour: "2-digit", minute: "2-digit" }) });
  if (new Date(today.getTime() - 86400000).toDateString() === d.toDateString()) return t("yesterday");
  return d.toLocaleDateString(tag, { day: "numeric", month: "short" });
}

/** An audit action, in words: "env.create" becomes "Created the gateway Acme". */
function describe(t: T, a: AuditEntry): string {
  const m = a.meta ?? {};
  const s = (k: string) => (typeof m[k] === "string" ? (m[k] as string) : "");
  switch (a.action) {
    case "env.create":
      return t("actions.envCreate", { name: s("name") });
    case "env.update":
      return t("actions.envUpdate");
    case "env.delete":
      return t("actions.envDelete", { slug: s("slug") });
    case "env.rotate_url":
      return t("actions.envRotate");
    case "env.revoke_key":
      return t("actions.envRevoke");
    case "tool.add":
      return t("actions.toolAdd", { alias: s("alias") || t("aSource") });
    case "tool.remove":
      return t("actions.toolRemove", { alias: s("alias") || t("aSource") });
    case "secret.add":
    case "secret.create":
      return t("actions.secretAdd", { name: s("name") });
    case "secret.rotate":
      return t("actions.secretRotate", { name: s("name") });
    case "secret.delete":
      return t("actions.secretDelete", { name: s("name") });
    case "team.invite":
      return t("actions.teamInvite", { email: s("email"), role: s("role") });
    case "team.join":
      return t("actions.teamJoin");
    case "team.remove":
      return t("actions.teamRemove");
    case "team.role":
      return t("actions.teamRole", { role: s("role") });
    case "env.member_add":
    case "assistant.member_add":
      return t("actions.memberAdd");
    case "env.member_remove":
    case "assistant.member_remove":
      return t("actions.memberRemove");
    case "org.update":
      return t("actions.orgUpdate");
    case "billing.downgrade":
      return t("actions.billingDowngrade");
  }
  return a.action.replace(/[._]/g, " ");
}

/** The pixel icon of an audit action: what it touched. */
function iconOf(action: string): { name: PixName; scale: number } {
  if (action.endsWith("rotate") || action === "env.rotate_url") return { name: "rotate", scale: 2 };
  if (action.startsWith("secret.")) return { name: "key", scale: 1 };
  if (action.startsWith("tool.")) return { name: "plug", scale: 2 };
  if (action.startsWith("team.") || action.includes("member_")) return { name: "user", scale: 2 };
  if (action === "env.create") return { name: "plus", scale: 2 };
  if (action === "env.delete") return { name: "x", scale: 2 };
  if (action === "env.revoke_key") return { name: "lock", scale: 1 };
  if (action.startsWith("billing.")) return { name: "card", scale: 1 };
  if (action.endsWith(".update")) return { name: "gear", scale: 2 };
  return { name: "log", scale: 2 };
}

export type Figure = { value: string; label: string; unit?: string; lamp?: "good" | "bad" };

/** A row of big pixel figures, each followed by what it counts. */
export function FigureStrip({ figures, className = "" }: { figures: Figure[]; className?: string }) {
  return (
    <Panel size="sm" className={`flex flex-col sm:flex-row ${className}`}>
      {figures.map((f, i) => (
        <div key={f.label} className={`flex min-h-[55px] min-w-0 flex-1 items-center px-4 py-2 ${i > 0 ? "border-ink max-sm:border-t-[1.5px] sm:border-l-[1.5px]" : ""}`}>
          <span className="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
            {f.lamp && <Lamp tone={f.lamp} className="h-2 w-2 self-center" />}
            <span className="px-num text-[30px] leading-none">{f.value}</span>
            {f.unit && <span className="px-num -ml-1.5 text-[16px] leading-none text-dim">{f.unit}</span>}
            <span className="text-[13px] text-dim">{f.label}</span>
          </span>
        </div>
      ))}
    </Panel>
  );
}

// A full bar is 20 blocks: 6 px each, 2 px apart.
const BLOCKS = 20;
const STEP = 8;

/** The top of the scale: 2, 4 or 10 times a power of ten, so the half-way mark is a whole number. */
function scaleTop(max: number): number {
  let p = 1;
  while (p * 10 < max) p *= 10;
  return (max <= 2 * p ? 2 : max <= 4 * p ? 4 : 10) * p;
}

/** Calls per day as stepped pixel bars, today's in blue. */
function DayBars({ days, className = "" }: { days: DayCount[]; className?: string }) {
  const t = useTranslations("activity");
  const locale = useLocale();
  const tag = locale === "fr" ? "fr-FR" : "en-GB";
  const top = scaleTop(Math.max(1, ...days.map((d) => d.n)));
  // A day is a calendar date: read in UTC, as the API counts it.
  const date = (iso: string, o: Intl.DateTimeFormatOptions) => new Date(iso).toLocaleDateString(tag, { ...o, timeZone: "UTC" });
  return (
    <Panel size="sm" className={className}>
      <PanelHead title={t("perDay")}>
        <span className="ml-auto text-[12.5px] text-dim">{t("lastDays", { n: days.length })}</span>
      </PanelHead>
      <div className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2 gap-y-2 px-3.5 pb-3.5 pt-5 font-mono text-[12px] leading-none text-dim">
        <div className="flex min-w-[26px] flex-col justify-between text-right" style={{ height: BLOCKS * STEP }} aria-hidden="true">
          <span className="-translate-y-1.5">{fmtNum(top, locale)}</span>
          <span>{fmtNum(top / 2, locale)}</span>
          <span className="translate-y-1.5">0</span>
        </div>
        <ol className="relative m-0 flex list-none items-end border-b-[1.5px] border-dashed border-ink p-0" style={{ height: BLOCKS * STEP }}>
          <li aria-hidden="true" className="px-rule absolute inset-x-0 top-0" />
          <li aria-hidden="true" className="px-rule absolute inset-x-0 top-1/2" />
          {days.map((d, i) => {
            const blocks = d.n <= 0 ? 0 : Math.max(1, Math.round((d.n / top) * BLOCKS));
            const label = t("dayCalls", { day: date(d.day, { weekday: "long", day: "numeric", month: "long" }), n: d.n });
            return (
              <li key={d.day} title={label} className="relative flex h-full min-w-0 flex-1 flex-col items-center justify-end pb-0.5">
                <span className="sr-only">{label}</span>
                {blocks > 0 && <span aria-hidden="true" className={`block w-5 max-w-[70%] ${i === days.length - 1 ? "text-accent" : "text-ink"}`} style={{ height: blocks * STEP - 2, backgroundImage: "repeating-linear-gradient(to top, currentColor 0 6px, transparent 6px 8px)" }} />}
              </li>
            );
          })}
        </ol>
        <span />
        <div className="flex leading-[1.3]" aria-hidden="true">
          {days.map((d, i) => (
            <span key={d.day} className={`min-w-0 flex-1 truncate text-center ${i === days.length - 1 ? "text-accent" : ""}`}>
              {date(d.day, { weekday: "short" })}
            </span>
          ))}
        </div>
      </div>
    </Panel>
  );
}

/**
 * The company's activity: the gateway calls of the last days when the API
 * reports them, and the audit log of what owners and admins changed.
 */
export function ActivityPanel({ week, days, audit }: { week: { calls: number; errors: number; envs: number } | null; days: DayCount[]; audit: AuditEntry[] }) {
  const t = useTranslations("activity");
  const locale = useLocale();
  return (
    <>
      {week && (
        <FigureStrip
          className="mt-3.5"
          figures={[
            { value: fmtNum(week.calls, locale), label: t("callsWeek", { n: days.length || 7 }) },
            { value: fmtNum(week.errors, locale), label: t("errors"), lamp: week.errors > 0 ? "bad" : "good" },
            { value: fmtNum(week.envs, locale), label: t("gateways", { n: week.envs }) },
          ]}
        />
      )}
      <div className="mt-4 grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_352px]">
        {days.length > 0 && <DayBars days={days} className="lg:order-2" />}
        <Panel size="sm" lift="blue" className={days.length > 0 ? "lg:order-1" : "lg:col-span-2"}>
          <PanelHead title={t("audit")} />
          {audit.length > 0 ? (
            <ul className="m-0 list-none p-0">
              {audit.map((a, i) => (
                <li key={a.id} className={`flex min-h-[44px] items-center gap-2.5 px-3.5 py-1.5 ${i > 0 ? "px-rule" : ""}`}>
                  <span aria-hidden="true" className="grid w-[18px] flex-none place-items-center text-accent">
                    <Pix {...iconOf(a.action)} />
                  </span>
                  <span className="flex min-w-0 flex-col leading-[1.3]">
                    <span className="text-[13px] font-medium text-ink">{describe(t, a)}</span>
                    <span className="text-[12px] text-dim">
                      {a.actorName || a.actorEmail || (a.actorId ? t("member") : t("system"))} · {when(t, a.ts, locale)}
                    </span>
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("empty")}</p>
          )}
        </Panel>
      </div>
    </>
  );
}
