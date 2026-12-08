"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { api, ApiError } from "@/lib/api";
import type { Machine, MachineEvent, MachineMetrics } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Input, Meter, Panel, Rail, ago } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { PANEL_IN, useFresh } from "./gateway-bits";
import { CALM, useLive } from "./live";
import { MachineDot, RouteChip } from "./network-panel";
import { RouteForm } from "./route-form";

/**
 * The company's machines: each with its tunnel, the gateways it serves and
 * the routes it may reach. The list reloads by itself while the page is
 * open, so a machine that enrols, connects or drops shows without a reload.
 */
export function MachinesPanel({ machines: rendered }: { machines: Machine[] }) {
  const t = useTranslations("machines");
  const [machines, reload] = useLive(rendered, () => api<{ machines: Machine[] }>("/v1/machines").then((r) => r.machines), CALM);
  // A machine steps in only when a refresh brings one the list did not have.
  const fresh = useFresh(machines.map((m) => m.id));
  return (
    <>
      <p className="m-0 mt-3 max-w-[90ch] text-[14px] leading-[1.55] text-text" style={{ textWrap: "pretty" }}>
        {t.rich("intro", { b: (c) => <strong className="font-semibold text-ink">{c}</strong> })}
      </p>
      {machines.length === 0 ? (
        <p className="m-0 mt-4 rounded-[10px] border-[1.5px] border-dashed border-dim px-4 py-3.5 text-[14px] leading-[1.5] text-dim">{t("empty")}</p>
      ) : (
        <ul className="m-0 mt-4 grid list-none gap-4 p-0">
          {machines.map((m) => (
            <li key={m.id} className="min-w-0" style={fresh.has(m.id) ? PANEL_IN : undefined}>
              <MachineRow m={m} onChanged={reload} />
            </li>
          ))}
        </ul>
      )}
    </>
  );
}

function MachineRow({ m, onChanged }: { m: Machine; onChanged: () => Promise<void> }) {
  const t = useTranslations("machines");
  const locale = useLocale();
  const router = useRouter();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [name, setName] = useState(m.name);
  const [events, setEvents] = useState<MachineEvent[] | null>(null);

  const run = async (fn: () => Promise<unknown>, msg?: string) => {
    setBusy(true);
    try {
      await fn();
      if (msg) toast(msg, "ok");
      void onChanged();
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setBusy(false);
    }
  };

  const loadEvents = async () => {
    if (events) return setEvents(null);
    try {
      const res = await api<{ events: MachineEvent[] }>(`/v1/machines/${m.id}/events?limit=50`);
      setEvents(res.events);
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };

  const disabled = m.status === "disabled";
  return (
    <Panel size="sm" className="relative">
      {/* The rail marches while the machine's tunnel is open. */}
      {m.online && !disabled && <Rail size="sm" className="absolute inset-x-0 top-0.5" />}
      <div className="flex flex-wrap items-center gap-x-[9px] gap-y-1.5 px-3.5 pb-2.5 pt-3.5">
        {renaming ? (
          <form
            className="flex min-w-0 flex-1 flex-wrap items-center gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              void run(() => api(`/v1/machines/${m.id}`, { method: "PATCH", body: { name: name.trim() } }), t("renamed")).then(() => setRenaming(false));
            }}
          >
            <Input aria-label={t("name")} value={name} onChange={(e) => setName(e.target.value)} className="min-w-[160px] max-w-[320px] flex-1" autoFocus />
            <Button type="submit" className="min-h-[34px]" disabled={busy || !name.trim()}>
              {t("save")}
            </Button>
            <Button
              variant="outline"
              className="min-h-[34px]"
              onClick={() => {
                setRenaming(false);
                setName(m.name);
              }}
            >
              {t("cancel")}
            </Button>
          </form>
        ) : (
          <>
            <h2 className="m-0 min-w-0 break-all font-display text-[17px] font-bold leading-[22px] tracking-[-0.02em] text-ink">{m.name}</h2>
            <MachineDot machine={m} />
            {m.status === "pending" && <Chip tone="blue">{t("pending")}</Chip>}
          </>
        )}
        <span className="font-mono text-[12px] leading-[22px] text-dim sm:ml-auto" suppressHydrationWarning>
          {m.os}/{m.arch} · v{m.version || "?"} · {t("seen", { ago: ago(m.lastSeenAt, locale) })}
        </span>
      </div>
      <div className="grid gap-x-6 gap-y-4 px-3.5 pb-3.5 min-[1000px]:grid-cols-[minmax(0,1fr)_minmax(0,1.5fr)]">
        <div className="min-w-0">
          <div className="text-[13px] leading-[1.5] text-text">
            {m.envs && m.envs.length > 0 ? (
              <>
                {t("attachedTo")}{" "}
                {m.envs.map((e, i) => (
                  <span key={e.id}>
                    {i > 0 && ", "}
                    <Link href={`/gateways/${e.slug}/network`} className="px-link">
                      {e.name}
                    </Link>
                  </span>
                ))}
              </>
            ) : (
              <span className="text-dim">{t("notAttached")}</span>
            )}
          </div>
          <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
            <Button variant="outline" size="sm" onClick={() => setRenaming(true)}>
              {t("rename")}
            </Button>
            <Button variant="outline" size="sm" disabled={busy} onClick={() => run(() => api(`/v1/machines/${m.id}`, { method: "PATCH", body: { status: disabled ? "active" : "disabled" } }), disabled ? t("enabled") : t("disabledToast"))}>
              {disabled ? t("enable") : t("disable")}
            </Button>
            <Button variant="outline" size="sm" aria-expanded={!!events} onClick={loadEvents}>
              {events ? t("hideEvents") : t("events")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => {
                if (!confirm(t("deleteConfirm", { name: m.name }))) return;
                void run(() => api(`/v1/machines/${m.id}`, { method: "DELETE" }), t("deleted"));
              }}
            >
              {t("delete")}
            </Button>
          </div>
          <MachineStats metrics={m.metrics} online={m.online && !disabled} locale={locale} />
          {events && (
            <div className="px-term mt-3 max-h-[280px] overflow-auto px-3 py-2 text-[12px] leading-[1.6]">
              {events.length === 0 && <div className="px-term-dim">{t("noEvents")}</div>}
              {events.map((ev, i) => (
                <div key={i} className="flex justify-between gap-3">
                  <span className={`flex-none ${ev.kind === "stream_denied" || ev.kind === "disconnected" ? "px-term-prompt" : ""}`}>{ev.kind}</span>
                  <span className="px-term-dim min-w-0 flex-1 truncate" title={ev.meta ? JSON.stringify(ev.meta) : ""}>
                    {ev.meta && Object.keys(ev.meta).length > 0 ? JSON.stringify(ev.meta) : ""}
                  </span>
                  <span className="px-term-dim flex-none" suppressHydrationWarning>
                    {ago(ev.ts, locale)}
                  </span>
                </div>
              ))}
            </div>
          )}
        </div>
        <div className="min-w-0 min-[1000px]:border-l-[1.5px] min-[1000px]:border-dashed min-[1000px]:border-[color:var(--dash)] min-[1000px]:pl-6">
          <div className="eyebrow mb-2">{t("routes")}</div>
          {m.routes.length === 0 ? (
            <div className="mb-3 text-[13px] leading-[1.5] text-dim">{t("noRoutes")}</div>
          ) : (
            <div className="mb-3 flex flex-wrap gap-1.5">
              {m.routes.map((r) => (
                <RouteChip key={r.id} route={r}>
                  <button
                    type="button"
                    className="-mr-[3px] grid h-4 w-4 flex-none cursor-pointer place-items-center rounded-[3px] bg-transparent p-0 text-dim hover:bg-ink hover:text-paper disabled:cursor-not-allowed"
                    title={t("removeRoute")}
                    aria-label={`${t("removeRoute")}: ${r.name}`}
                    disabled={busy}
                    onClick={() => {
                      if (!confirm(t("removeRouteConfirm", { name: r.name }))) return;
                      void run(() => api(`/v1/machines/${m.id}/routes/${r.id}`, { method: "DELETE" }), t("routeRemoved"));
                    }}
                  >
                    <Pix name="x" scale={1} />
                  </button>
                </RouteChip>
              ))}
            </div>
          )}
          <RouteForm machineId={m.id} onAdded={onChanged} />
        </div>
      </div>
    </Panel>
  );
}

function fmtMem(usedMb: number, totalMb: number, locale: string, unitGb: string, unitMb: string): string {
  const tag = locale === "fr" ? "fr-FR" : "en-GB";
  if (totalMb < 1024) {
    return `${usedMb} / ${totalMb} ${unitMb}`;
  }
  const u = usedMb / 1024;
  const tot = totalMb / 1024;
  const fmt = (n: number, d: number) => n.toLocaleString(tag, { minimumFractionDigits: d, maximumFractionDigits: d });
  return `${fmt(u, u >= 100 ? 0 : 1)} / ${fmt(tot, tot >= 10 ? 0 : 1)} ${unitGb}`;
}

function fmtDisk(usedGb: number, totalGb: number, locale: string, unitGb: string): string {
  const tag = locale === "fr" ? "fr-FR" : "en-GB";
  const fmt = (n: number, d: number) => n.toLocaleString(tag, { minimumFractionDigits: d, maximumFractionDigits: d });
  return `${fmt(usedGb, usedGb >= 100 ? 0 : 1)} / ${fmt(totalGb, totalGb >= 100 ? 0 : 1)} ${unitGb}`;
}

function MachineStats({ metrics, online, locale }: { metrics?: MachineMetrics | null; online: boolean; locale: string }) {
  const t = useTranslations("machines.stats");
  if (!metrics) {
    if (!online) return null;
    return (
      <div className="mt-3 rounded-[8px] border border-dashed border-hair bg-ground px-3 py-2 font-mono text-[12px] text-dim">
        {t("waiting")}
      </div>
    );
  }
  const tag = locale === "fr" ? "fr-FR" : "en-GB";
  const pct = (v: number) => `${Math.round(v)}%`;
  const load = metrics.load1.toLocaleString(tag, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  const cpuTone = metrics.cpuPct >= 85 ? "bad" : metrics.cpuPct >= 70 ? "warn" : "accent";
  const memTone = metrics.memPct >= 85 ? "bad" : metrics.memPct >= 70 ? "warn" : "accent";
  const diskTone = metrics.diskPct >= 90 ? "bad" : metrics.diskPct >= 80 ? "warn" : "ink";
  const items = [
    {
      key: "cpu",
      label: t("cpu"),
      value: metrics.cpuPct,
      tone: cpuTone as "accent" | "warn" | "bad" | "ink",
      live: online,
      sub: metrics.cpuCores > 0 ? t("cpuSub", { cores: metrics.cpuCores, load }) : t("loadOnly", { load }),
    },
    {
      key: "ram",
      label: t("ram"),
      value: metrics.memPct,
      tone: memTone as "accent" | "warn" | "bad" | "ink",
      live: online,
      sub: metrics.memTotalMb > 0 ? fmtMem(metrics.memUsedMb, metrics.memTotalMb, locale, t("gb"), t("mb")) : "",
    },
    {
      key: "disk",
      label: t("disk"),
      value: metrics.diskPct,
      tone: diskTone as "accent" | "warn" | "bad" | "ink",
      live: false,
      sub: metrics.diskTotalGb > 0 ? fmtDisk(metrics.diskUsedGb, metrics.diskTotalGb, locale, t("gb")) : "",
    },
  ];
  return (
    <div className={`mt-3 grid grid-cols-3 gap-3 rounded-[8px] border border-hair bg-ground px-3 py-2.5 max-sm:grid-cols-1 ${online ? "" : "opacity-65"}`}>
      {items.map((it) => (
        <div key={it.key} className="min-w-0">
          <div className="flex items-baseline justify-between gap-2 whitespace-nowrap">
            <span className="text-[12px] font-semibold uppercase tracking-[0.04em] text-dim">{it.label}</span>
            <span className="px-num text-[17px] leading-5 tabular-nums">{pct(it.value)}</span>
          </div>
          <Meter pct={it.value} slots={10} tone={it.tone} live={it.live} label={it.label} valueText={pct(it.value)} className="mt-1" />
          {it.sub && (
            <div className="mt-1 truncate font-mono text-[11px] leading-[14px] text-dim tabular-nums" title={it.sub}>
              {it.sub}
            </div>
          )}
        </div>
      ))}
    </div>
  );
}
