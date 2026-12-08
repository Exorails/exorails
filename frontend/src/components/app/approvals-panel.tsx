"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { api, ApiError } from "@/lib/api";
import type { ToolApproval } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Input, Lamp, Panel, PanelHead, ago } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { PANEL_IN } from "./gateway-bits";

type ApprovalsPayload = {
  approvals: ToolApproval[];
  pendingCount: number;
  role: string;
};

function statusTone(status: string): "good" | "warn" | "bad" | "blue" | undefined {
  switch (status) {
    case "approved":
      return "good";
    case "pending":
      return "warn";
    case "denied":
    case "expired":
      return "bad";
    default:
      return undefined;
  }
}

/**
 * Live human-in-the-loop approval inbox: admins inspect paused MCP tool calls,
 * review redacted arguments, and approve or deny execution immediately.
 */
export function ApprovalsPanel({ initial }: { initial: ApprovalsPayload }) {
  const t = useTranslations("approvals");
  const locale = useLocale();
  const router = useRouter();
  const toast = useToast();
  const [data, setData] = useState<ApprovalsPayload>(initial);
  const [filter, setFilter] = useState<"pending" | "all">("pending");
  const [notes, setNotes] = useState<Record<string, string>>({});
  const [busyId, setBusyId] = useState<string | null>(null);
  const canDecide = data.role === "owner" || data.role === "admin";

  const refresh = async (mode = filter) => {
    try {
      const res = await api<ApprovalsPayload>(`/v1/approvals?status=${mode}&limit=80`);
      setData(res);
    } catch {
      /* ignore transient poll error */
    }
  };

  useEffect(() => {
    let active = true;
    const poll = () => {
      api<ApprovalsPayload>(`/v1/approvals?status=${filter}&limit=80`)
        .then((res) => {
          if (active) setData(res);
        })
        .catch(() => {});
    };
    const id = setInterval(poll, 4000);
    return () => {
      active = false;
      clearInterval(id);
    };
  }, [filter]);

  const switchFilter = (next: "pending" | "all") => {
    setFilter(next);
    void refresh(next);
  };

  const decide = async (item: ToolApproval, action: "approve" | "deny") => {
    setBusyId(item.id);
    try {
      await api(`/v1/approvals/${item.id}/${action}`, {
        method: "POST",
        body: { note: (notes[item.id] ?? "").trim() },
      });
      toast(action === "approve" ? t("approvedToast", { tool: item.exposedName || item.toolName }) : t("deniedToast", { tool: item.exposedName || item.toolName }), action === "approve" ? "ok" : "bad");
      await refresh(filter);
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setBusyId(null);
    }
  };

  const pending = data.approvals.filter((a) => a.status === "pending");
  const visible = filter === "pending" ? pending : data.approvals;

  return (
    <div className="mt-4 grid gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <Button size="sm" variant={filter === "pending" ? "ink" : "outline"} onClick={() => switchFilter("pending")}>
            {t("filterPending")}
            {data.pendingCount > 0 && <span className="ml-1.5 font-mono text-[11.5px]">({data.pendingCount})</span>}
          </Button>
          <Button size="sm" variant={filter === "all" ? "ink" : "outline"} onClick={() => switchFilter("all")}>
            {t("filterAll")}
          </Button>
        </div>
        <div className="flex items-center gap-2 text-[12.5px] text-dim">
          <Lamp tone={data.pendingCount > 0 ? "warn" : "good"} live={data.pendingCount > 0} />
          <span>{data.pendingCount > 0 ? t("waitingCount", { n: data.pendingCount }) : t("livePolling")}</span>
          <Button size="sm" variant="outline" onClick={() => void refresh(filter)}>
            {t("refresh")}
          </Button>
        </div>
      </div>

      {visible.length === 0 ? (
        <Panel size="sm">
          <div className="flex items-start gap-3 px-4 py-5">
            <Pix name="shield" scale={1} className="mt-0.5 text-good" />
            <div className="min-w-0">
              <div className="text-[14px] font-semibold text-ink">{filter === "pending" ? t("emptyPendingTitle") : t("emptyAllTitle")}</div>
              <p className="m-0 mt-1 max-w-[74ch] text-[13.5px] leading-[1.5] text-text">{t("emptyHelp")}</p>
            </div>
          </div>
        </Panel>
      ) : (
        <div className="grid gap-3">
          {visible.map((item) => {
            const isPending = item.status === "pending";
            const argsPretty = JSON.stringify(item.argumentsRedacted ?? {}, null, 2);
            return (
              <Panel key={item.id} size="sm" lift={isPending} style={PANEL_IN}>
                <PanelHead
                  title={item.exposedName || item.toolName}
                  action={
                    <div className="flex flex-wrap items-center gap-2">
                      {item.envSlug ? (
                        <Link href={`/gateways/${item.envSlug}/tools`} className="px-link font-mono text-[12px]">
                          {item.envName || item.envSlug}
                        </Link>
                      ) : item.envName ? (
                        <span className="font-mono text-[12px] text-dim">{item.envName}</span>
                      ) : null}
                      <Chip tone={statusTone(item.status)} live={isPending}>
                        {t(`status.${item.status}` as Parameters<typeof t>[0])}
                      </Chip>
                    </div>
                  }
                />
                <div className="grid gap-3 px-3.5 py-3">
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[13px] text-text">
                    <span>
                      <strong className="font-semibold text-ink">{t("server")}:</strong> <code className="font-mono text-[12.5px]">{item.serverAlias}</code>
                    </span>
                    <span>
                      <strong className="font-semibold text-ink">{t("caller")}:</strong> {item.requestedByLabel || "—"}
                    </span>
                    {item.agent && (
                      <span>
                        <strong className="font-semibold text-ink">{t("agent")}:</strong> <code className="font-mono text-[12.5px]">{item.agent}</code>
                      </span>
                    )}
                    <span className="text-dim" suppressHydrationWarning>
                      {ago(item.createdAt, locale)}
                    </span>
                  </div>

                  <div>
                    <div className="mb-1 text-[12px] font-semibold uppercase tracking-[0.04em] text-dim">{t("arguments")}</div>
                    <pre className="m-0 max-h-[220px] overflow-auto rounded-md border-[1.5px] border-ink/20 bg-ground p-2.5 font-mono text-[12px] leading-[1.45] text-ink">{argsPretty}</pre>
                  </div>

                  {isPending && canDecide ? (
                    <div className="flex flex-wrap items-center gap-2.5 pt-1">
                      <Input
                        value={notes[item.id] ?? ""}
                        onChange={(e) => setNotes({ ...notes, [item.id]: e.target.value })}
                        placeholder={t("notePlaceholder")}
                        className="min-w-[200px] flex-1 text-[13px]"
                        disabled={busyId === item.id}
                      />
                      <Button disabled={busyId === item.id} onClick={() => void decide(item, "approve")}>
                        {t("approve")}
                      </Button>
                      <Button variant="outline" disabled={busyId === item.id} onClick={() => void decide(item, "deny")}>
                        {t("deny")}
                      </Button>
                    </div>
                  ) : (
                    <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[12.5px] text-dim">
                      {item.decidedByEmail && <span>{t("decidedBy", { email: item.decidedByEmail })}</span>}
                      {item.decisionNote && <span className="text-ink">“{item.decisionNote}”</span>}
                      {item.decidedAt && <span suppressHydrationWarning>{ago(item.decidedAt, locale)}</span>}
                    </div>
                  )}
                </div>
              </Panel>
            );
          })}
        </div>
      )}
    </div>
  );
}
