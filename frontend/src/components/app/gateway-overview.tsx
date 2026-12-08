"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { api, ApiError } from "@/lib/api";
import type { Call, EnvView } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Input, LinkButton, Panel, PanelHead, PanelLink, Secret, StatusDot } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { CallStatus, ROW_IN, callTime, useFreshCalls } from "./calls-table";
import { EnvUrlCard } from "./env-url-card";
import { CallPlate, ToolPlate, toolHealth } from "./tool-icon";
import { forgetToken } from "./token-store";

/** A gateway at a glance: its URL, its tools, its last calls; its name and deletion for those who may. */
export function GatewayOverview({ view, recent, mcpUrl, role }: { view: EnvView; recent: Call[]; mcpUrl: string; role: string }) {
  const t = useTranslations("gatewayOverview");
  const locale = useLocale();
  const env = view.environment;
  const router = useRouter();
  const toast = useToast();
  const admin = role === "owner" || role === "admin";
  const [name, setName] = useState(env.name);
  const [saving, setSaving] = useState(false);
  const [confirm, setConfirm] = useState(false);
  // A row drops in only when a refresh of the page brings a call it did not have.
  const fresh = useFreshCalls(recent);
  const base = `/gateways/${env.slug}`;
  const connect = (
    <div className="flex min-w-0 flex-col items-start gap-1.5">
      <LinkButton href={`${base}/connect`} variant="outline" arrow>
        {t("openConnect")}
      </LinkButton>
      <span className="text-[12.5px] leading-[1.3] text-dim">{t("clients")}</span>
    </div>
  );
  return (
    <>
      <div className="mt-5">
        {view.urlMasked ? (
          <EnvUrlCard envId={env.id} publicId={env.publicId} slug={env.slug} mcpUrl={mcpUrl} urlMasked={view.urlMasked} freshToken={view.token ?? null} policy={env.authPolicy ?? "url"} asideLabel={t("connect")} aside={connect} />
        ) : (
          <Panel size="sm" className="grid gap-4 px-[18px] py-4">
            <p className="m-0 text-[14px] leading-[1.5] text-text">{t("notListed")}</p>
            {connect}
          </Panel>
        )}
      </div>

      <div className="mt-[22px] grid items-start gap-4 min-[1100px]:grid-cols-[minmax(0,1fr)_352px]">
        <Panel size="sm">
          <PanelHead title={t("tools")} count={view.tools.length} action={<PanelLink href={`${base}/tools`}>{admin ? t("manage") : t("see")}</PanelLink>} />
          {view.tools.length > 0 ? (
            <div className="overflow-x-auto">
              <table className="px-table">
                <thead>
                  <tr>
                    <th>{t("tool")}</th>
                    <th>{t("key")}</th>
                    <th>{t("status")}</th>
                  </tr>
                </thead>
                <tbody>
                  {view.tools.map((tool) => {
                    const builtIn = tool.kind === "connector";
                    const personal = tool.authMode === "oauth" && tool.grantMode === "personal";
                    const label = tool.label && tool.label !== tool.alias ? tool.label : "";
                    return (
                      <tr key={tool.id}>
                        <td>
                          <div className="flex items-center gap-2.5">
                            <ToolPlate tool={tool} />
                            <div className="min-w-0">
                              <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
                                <span className="font-mono text-[13px] font-medium text-ink">{tool.alias}</span>
                                <Chip tone={builtIn ? "blue" : "ink"}>{builtIn ? t("builtIn") : t("mcpServer")}</Chip>
                              </div>
                              {(label || personal) && <div className="mt-0.5 text-[12px] leading-[1.3] text-dim">{[label, personal ? t("ownAccount") : ""].filter(Boolean).join(" · ")}</div>}
                            </div>
                          </div>
                        </td>
                        <td className="whitespace-nowrap">
                          {tool.secretId ? (
                            <Secret />
                          ) : tool.authMode === "oauth" ? (
                            <span className="text-[13px] text-text">{t("oauth")}</span>
                          ) : (
                            <span className="text-dim" role="img" aria-label={t("noKey")}>
                              —
                            </span>
                          )}
                        </td>
                        <td className="whitespace-nowrap">
                          <StatusDot status={toolHealth(tool)} />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="grid justify-items-start gap-3.5 px-3.5 py-4">
              <p className="m-0 text-[14px] leading-[1.5] text-text">{t("noTools")}</p>
              {admin && (
                <LinkButton href={`${base}/tools`} arrow>
                  {t("addTools")}
                </LinkButton>
              )}
            </div>
          )}
        </Panel>
        <Panel size="sm">
          <PanelHead title={t("recent")} action={<PanelLink href={`${base}/activity`}>{t("all")}</PanelLink>} />
          {recent.length > 0 ? (
            <ul className="m-0 list-none overflow-hidden p-0">
              {recent.map((c, i) => (
                <li key={c.id} title={c.errorText ?? undefined} className={`flex min-h-[49px] items-center gap-2.5 px-3.5 py-1.5 ${i > 0 ? "px-rule" : ""}`} style={fresh.has(c.id) ? ROW_IN : undefined}>
                  <CallPlate call={c} tools={view.tools} />
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="truncate font-mono text-[12.5px] leading-[18px] text-ink">{c.toolName}</span>
                    <span className="flex items-center gap-1.5 text-[13px] leading-4 text-dim">
                      <span className="truncate">{c.agent}</span>
                      <span aria-hidden="true">·</span>
                      <span className="flex-none tabular-nums" suppressHydrationWarning>
                        {callTime(c.ts, locale)}
                      </span>
                      <span className="ml-auto flex-none pl-1 tabular-nums text-text">{c.latencyMs} ms</span>
                    </span>
                  </span>
                  <CallStatus status={c.status} />
                </li>
              ))}
            </ul>
          ) : (
            <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("noCalls")}</p>
          )}
        </Panel>
      </div>

      {admin && (
        <Panel size="sm" className="mt-[22px]">
          <PanelHead title={t("settings")} />
          <div className="px-3.5 py-4">
            <form
              className="flex max-w-[560px] flex-wrap items-end gap-2.5"
              onSubmit={async (e) => {
                e.preventDefault();
                if (!name.trim() || name.trim() === env.name) return;
                setSaving(true);
                try {
                  await api(`/v1/environments/${env.slug}`, { method: "PATCH", body: { name: name.trim() } });
                  toast(t("renamed"), "ok");
                  router.refresh();
                } catch (err) {
                  toast((err as ApiError).message, "bad");
                } finally {
                  setSaving(false);
                }
              }}
            >
              <Field label={t("name")} htmlFor="gateway-name" className="min-w-[200px] flex-1">
                <Input id="gateway-name" value={name} onChange={(e) => setName(e.target.value)} />
              </Field>
              <Button type="submit" variant="outline" className="min-h-[34px]" disabled={saving || !name.trim() || name.trim() === env.name}>
                {saving ? t("saving") : t("rename")}
              </Button>
            </form>
            <p className="m-0 mt-3 max-w-[70ch] text-[12.5px] leading-[1.5] text-dim">
              {t.rich("moreSettings", {
                link: (c) => (
                  <Link href={`${base}/connect#settings`} className="px-link">
                    {c}
                  </Link>
                ),
              })}
            </p>
          </div>
          {role === "owner" && (
            <div className="px-rule flex flex-wrap items-center justify-between gap-x-4 gap-y-2.5 px-3.5 py-3">
              <span className="min-w-0 flex-1 basis-[260px] text-[13px] leading-[1.45] text-dim">{t("deleteHelp")}</span>
              <Button
                variant="outline"
                className={confirm ? "border-bad text-bad" : ""}
                onClick={async () => {
                  if (!confirm) return setConfirm(true);
                  try {
                    await api(`/v1/environments/${env.slug}`, { method: "DELETE" });
                    forgetToken(env.id);
                    toast(t("deleted"), "ok");
                    router.push("/gateways");
                    router.refresh();
                  } catch (err) {
                    toast((err as ApiError).message, "bad");
                  }
                }}
              >
                {confirm ? t("confirmDelete") : t("delete")}
              </Button>
            </div>
          )}
        </Panel>
      )}

      <p className="m-0 mt-4 flex items-center gap-2 text-[13px] text-dim">
        <Pix name="lock" scale={1} />
        {t("writeOnly")}
      </p>
    </>
  );
}
