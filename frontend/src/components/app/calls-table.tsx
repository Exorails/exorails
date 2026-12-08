"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useState } from "react";
import { api } from "@/lib/api";
import { callStatusCode, type Call } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Panel, PanelHead, fmtNum } from "@/components/ui/primitives";
import { FigureStrip } from "./activity-panel";
import { CallPlate, ToolPlate, type ToolRef } from "./tool-icon";

/** A call's time: the clock for today's, the day and the clock before. */
export function callTime(iso: string, locale: string): string {
  const d = new Date(iso);
  const tag = locale === "fr" ? "fr-FR" : "en-GB";
  const today = new Date().toDateString() === d.toDateString();
  return today ? d.toLocaleTimeString(tag, { hour: "2-digit", minute: "2-digit", second: "2-digit" }) : d.toLocaleString(tag, { day: "2-digit", month: "short", hour: "2-digit", minute: "2-digit" });
}

/** A call's outcome: OK, or the status code it answered. */
export function CallStatus({ status }: { status: string }) {
  const t = useTranslations("calls");
  return <Chip tone={status === "ok" ? "good" : "bad"}>{status === "ok" ? t("ok") : callStatusCode(status)}</Chip>;
}

/** The entrance of a row a refresh just brought. */
export const ROW_IN = { animation: "xd-drop 0.3s steps(4), xd-flash 1.2s steps(6)" };

const NONE: ReadonlySet<number> = new Set();

/** The calls a refresh brought since the list was last rendered: none on the first render. */
export function useFreshCalls(rows: Call[]): ReadonlySet<number> {
  const [seen, setSeen] = useState<{ rows: Call[]; fresh: ReadonlySet<number> }>({ rows, fresh: NONE });
  if (seen.rows !== rows) {
    const known = new Set(seen.rows.map((c) => c.id));
    setSeen({ rows, fresh: new Set(rows.filter((c) => !known.has(c.id)).map((c) => c.id)) });
  }
  return seen.fresh;
}

type Props = {
  slug: string;
  initial: Call[];
  nextCursor: string;
  /** The gateway's tools: the filter's choices and the plates of the rows. */
  tools: ToolRef[];
  tool: string;
  last24h: { total: number; errors: number; p95: number } | null;
  /** Says under the table that call arguments are not kept. */
  argsNotStored?: boolean;
  adminPath?: string;
};

/**
 * A gateway's calls: the last day in figures, then the log, filtered by tool
 * and loaded page by page. Give it the filter as `key`, so a new filter
 * starts a new list.
 */
export function CallsTable({ slug, initial, nextCursor, tools, tool, last24h, argsNotStored, adminPath }: Props) {
  const t = useTranslations("calls");
  const locale = useLocale();
  const [list, setList] = useState<{ initial: Call[]; rows: Call[]; cursor: string; fresh: ReadonlySet<number> }>({ initial, rows: initial, cursor: nextCursor, fresh: NONE });
  const [loading, setLoading] = useState(false);
  if (list.initial !== initial) {
    // A refresh: its new calls go on top of the pages already loaded, unless
    // so many came that the two no longer touch.
    const known = new Set(list.rows.map((c) => c.id));
    const added = initial.filter((c) => !known.has(c.id));
    const empty = list.rows.length === 0;
    const touches = empty || added.length < initial.length;
    setList(touches ? { initial, rows: [...added, ...list.rows], cursor: empty ? nextCursor : list.cursor, fresh: new Set(added.map((c) => c.id)) } : { initial, rows: initial, cursor: nextCursor, fresh: NONE });
  }
  const { rows, cursor, fresh } = list;
  const base = adminPath ?? `/v1/environments/${slug}/calls`;
  const page = `/gateways/${slug}/activity`;
  const pick = (on: boolean) => `flex h-6 flex-none items-center gap-[5px] rounded-[5px] border-[1.5px] border-ink pr-[7px] text-[12px] leading-none no-underline ${on ? "bg-ink text-paper hover:text-paper" : "bg-paper text-ink hover:bg-ground"}`;
  return (
    <>
      {last24h && (
        <FigureStrip
          className="mt-5"
          figures={[
            { value: fmtNum(last24h.total, locale), label: t("kpiCalls") },
            { value: fmtNum(last24h.errors, locale), label: t("kpiErrors"), lamp: last24h.errors > 0 ? "bad" : "good" },
            { value: fmtNum(last24h.p95, locale), unit: "ms", label: t("kpiP95") },
          ]}
        />
      )}
      <Panel size="sm" lift="blue" className={last24h ? "mt-4" : "mt-5"}>
        <PanelHead title={t("title")} />
        {tools.length > 0 && (
          <nav aria-label={t("filter")} className="flex flex-wrap gap-[5px] px-3.5 py-2.5">
            <Link href={page} scroll={false} aria-current={tool === "all" ? "true" : undefined} className={`${pick(tool === "all")} pl-[7px] font-semibold`}>
              {t("all")}
            </Link>
            {tools.map((x) => (
              <Link key={x.id} href={`${page}?tool=${encodeURIComponent(x.alias)}`} scroll={false} aria-current={tool === x.alias ? "true" : undefined} className={`${pick(tool === x.alias)} pl-0.5 font-mono font-medium`}>
                <ToolPlate tool={x} size={18} />
                {x.alias}
              </Link>
            ))}
          </nav>
        )}
        {rows.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="px-table min-w-[660px]">
              <thead>
                <tr className={tools.length > 0 ? "px-rule" : undefined}>
                  <th>{t("time")}</th>
                  <th>{t("who")}</th>
                  <th>{t("sourceOrAction")}</th>
                  <th>{t("status")}</th>
                  <th className="num">{t("latency")}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((c) => (
                  <tr key={c.id} title={c.errorText ?? undefined} style={fresh.has(c.id) ? ROW_IN : undefined}>
                    <td className="whitespace-nowrap font-mono text-[12.5px] text-text" suppressHydrationWarning>
                      {callTime(c.ts, locale)}
                    </td>
                    <td className="whitespace-nowrap font-medium text-ink">{c.agent}</td>
                    <td className="w-full max-w-0">
                      <span className="flex items-center gap-2">
                        <CallPlate call={c} tools={tools} />
                        <span className="min-w-0 truncate font-mono text-[12.5px] text-ink">
                          {c.toolName}
                          {c.errorText && <span className="ml-2 text-dim">— {c.errorText.slice(0, 80)}</span>}
                        </span>
                      </span>
                    </td>
                    <td>
                      <CallStatus status={c.status} />
                    </td>
                    <td className="num whitespace-nowrap text-[13.5px] text-ink">{c.latencyMs} ms</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className={`m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim ${tools.length > 0 ? "px-rule" : ""}`}>{t("empty")}</p>
        )}
        {(cursor || argsNotStored) && (
          <div className="flex min-h-8 flex-wrap items-center gap-x-4 gap-y-2 border-t-[1.5px] border-ink bg-ground px-3.5 py-2">
            {cursor && (
              <Button
                variant="outline"
                size="sm"
                disabled={loading}
                onClick={async () => {
                  setLoading(true);
                  try {
                    const qs = new URLSearchParams({ cursor, limit: "50" });
                    if (tool !== "all") qs.set("tool", tool);
                    const more = await api<{ calls: Call[]; nextCursor: string }>(`${base}?${qs}`);
                    setList((l) => ({ ...l, rows: [...l.rows, ...more.calls], cursor: more.nextCursor }));
                  } finally {
                    setLoading(false);
                  }
                }}
              >
                {loading ? t("loading") : t("loadMore")}
              </Button>
            )}
            {argsNotStored && (
              <span className="flex items-center gap-2 text-[12.5px] text-dim">
                <Pix name="lock" scale={1} />
                {t("noArgs")}
              </span>
            )}
          </div>
        )}
      </Panel>
    </>
  );
}
