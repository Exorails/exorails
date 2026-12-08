"use client";

import { useLocale, useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { Fragment, useState, type ReactNode } from "react";
import { api, ApiError } from "@/lib/api";
import type { Secret } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Field, Input, Panel, PanelHead, Rail, Secret as Masked, ago, fmtDate } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { ErrorLine, PANEL_IN, ROW_IN, useFresh } from "./gateway-bits";
import { ToolPlate, type ToolRef } from "./tool-icon";

// The form panels sit beside the table on a wide screen, above it otherwise.
const SIDE = "min-w-0 min-[1320px]:col-start-2 min-[1320px]:row-start-1";

/** A stop of the "at call time" rail: a plate and its name. */
function Station({ label, ink, children }: { label: string; ink?: boolean; children: ReactNode }) {
  return (
    <div className="relative z-[1] flex w-[84px] flex-col items-center gap-[5px]">
      <span className={`grid h-[34px] w-[34px] place-items-center rounded-lg border-[1.5px] border-ink ${ink ? "bg-ink text-paper" : "bg-paper text-ink"}`}>{children}</span>
      <span className="max-w-full truncate text-[12.5px] font-semibold leading-[1.3] text-ink">{label}</span>
    </div>
  );
}

/**
 * A gateway's credentials: names, dates and the tools that use them. A value
 * is typed once, to add or to replace, and never comes back from the API.
 */
export function SecretsPanel({ slug, secrets, tools = [] }: { slug: string; secrets: Secret[]; tools?: ToolRef[] }) {
  const t = useTranslations("credentials");
  const locale = useLocale();
  const router = useRouter();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [rotating, setRotating] = useState<string | null>(null);
  const [rotateValue, setRotateValue] = useState("");
  const [blocked, setBlocked] = useState<{ id: string; msg: string } | null>(null);
  const [busy, setBusy] = useState(false);
  // A row drops in only when a refresh brings a credential the table did not have.
  const fresh = useFresh(secrets.map((s) => s.id));
  const replacing = secrets.find((s) => s.id === rotating);
  // The tool drawn at the end of the rail: one that really uses a credential here.
  const sample = tools.find((x) => secrets.some((s) => s.usedBy.includes(x.alias)));
  const closeReplace = () => {
    setRotating(null);
    setRotateValue("");
  };
  return (
    <>
      <div className="mt-5 flex flex-wrap items-center gap-x-4 gap-y-3">
        <div className="flex min-w-0 flex-1 basis-[320px] items-start gap-2.5">
          <Pix name="lock" className="mt-[3px] text-accent" />
          <p className="m-0 min-w-0 max-w-[82ch] text-[13.5px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
            <b className="block font-semibold text-ink">{t("introLead")}</b>
            {t("intro")}
          </p>
        </div>
        <Button
          className="flex-none"
          aria-expanded={open}
          onClick={() => {
            setOpen(true);
            closeReplace();
          }}
        >
          <Pix name="plus" />
          {t("add")}
        </Button>
      </div>
      <div className="mt-3.5 grid grid-cols-1 items-start gap-4 min-[1320px]:grid-cols-[minmax(0,1fr)_292px]">
        {open && (
          <Panel size="sm" lift className={SIDE} style={PANEL_IN}>
            <PanelHead title={t("add")} action={<Pix name="key" className="text-accent" />} />
            <form
              className="grid gap-3 p-3.5"
              onSubmit={async (e) => {
                e.preventDefault();
                if (!name.trim() || !value) return setError(t("both"));
                setBusy(true);
                try {
                  await api(`/v1/environments/${slug}/secrets`, { method: "POST", body: { name, value } });
                  setOpen(false);
                  setName("");
                  setValue("");
                  setError(null);
                  toast(t("stored"), "ok");
                  router.refresh();
                } catch (err) {
                  setError((err as ApiError).message);
                } finally {
                  setBusy(false);
                }
              }}
            >
              <Field label={t("name")} htmlFor="secret-name">
                <Input id="secret-name" mono value={name} onChange={(e) => setName(e.target.value)} placeholder="NOTION_TOKEN" autoComplete="off" autoFocus />
              </Field>
              <Field label={t("value")} htmlFor="secret-value" hint={t("valueHint")}>
                <textarea id="secret-value" className="px-field font-mono text-[12.5px] leading-[1.5]" rows={3} spellCheck={false} autoComplete="off" value={value} onChange={(e) => setValue(e.target.value)} placeholder={t("valuePlaceholder")} />
              </Field>
              {error && <ErrorLine>{error}</ErrorLine>}
              <div className="flex flex-wrap items-center gap-2.5">
                <Button type="submit" disabled={busy}>
                  {busy ? t("storing") : t("addShort")}
                </Button>
                <Button
                  variant="outline"
                  onClick={() => {
                    setOpen(false);
                    setError(null);
                  }}
                >
                  {t("cancel")}
                </Button>
              </div>
            </form>
          </Panel>
        )}
        {replacing && (
          <Panel size="sm" lift className={SIDE} style={PANEL_IN}>
            <PanelHead title={t("replace")}>
              <span className="min-w-0 flex-1 truncate font-mono text-[12.5px] text-text">{replacing.name}</span>
            </PanelHead>
            <form
              className="grid gap-3 p-3.5"
              onSubmit={async (e) => {
                e.preventDefault();
                if (!rotateValue) return;
                setBusy(true);
                try {
                  await api(`/v1/environments/${slug}/secrets/${replacing.id}`, { method: "PUT", body: { value: rotateValue } });
                  closeReplace();
                  toast(t("replaced"), "ok");
                  router.refresh();
                } catch (err) {
                  toast((err as ApiError).message, "bad");
                } finally {
                  setBusy(false);
                }
              }}
            >
              <Field label={t("value")} htmlFor="secret-new-value" hint={t("replaceTitle")}>
                {/* Remounted for each credential, so the field is focused again. */}
                <textarea key={replacing.id} id="secret-new-value" className="px-field font-mono text-[12.5px] leading-[1.5]" rows={3} spellCheck={false} autoComplete="off" value={rotateValue} onChange={(e) => setRotateValue(e.target.value)} placeholder={t("newValue")} autoFocus />
              </Field>
              <div className="flex flex-wrap items-center gap-2.5">
                <Button type="submit" disabled={busy}>
                  {busy ? t("saving") : t("save")}
                </Button>
                <Button variant="outline" onClick={closeReplace}>
                  {t("cancel")}
                </Button>
              </div>
            </form>
          </Panel>
        )}
        <Panel size="sm" className="min-w-0 min-[1320px]:col-start-1 min-[1320px]:row-start-1 min-[1320px]:row-end-3">
          <PanelHead title={t("title")} count={secrets.length} />
          {secrets.length > 0 ? (
            <div className="overflow-x-auto">
              <table className="px-table min-w-[680px]">
                <thead>
                  <tr>
                    <th>{t("credential")}</th>
                    <th>{t("created")}</th>
                    <th>{t("lastUsed")}</th>
                    <th>{t("usedBy")}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {secrets.map((s) => (
                    <Fragment key={s.id}>
                      <tr className={rotating === s.id ? "bg-ground" : undefined} style={fresh.has(s.id) ? ROW_IN : undefined}>
                        <td>
                          <div className="flex items-start gap-2">
                            <Pix name="key" scale={1} className="mt-[5px] text-ink" />
                            <div className="grid min-w-[150px] gap-[5px]">
                              <span className="break-all font-mono text-[12.5px] font-medium leading-4 text-ink">{s.name}</span>
                              <Masked />
                            </div>
                          </div>
                        </td>
                        <td className="whitespace-nowrap text-[13px] text-text">{fmtDate(s.rotatedAt ?? s.createdAt, locale)}</td>
                        <td className={`whitespace-nowrap text-[13px] tabular-nums ${s.lastUsedAt ? "text-text" : "text-dim"}`} suppressHydrationWarning>
                          {ago(s.lastUsedAt, locale)}
                        </td>
                        <td>
                          {s.usedBy.length > 0 ? (
                            <div className="flex flex-wrap gap-x-2.5 gap-y-1">
                              {s.usedBy.map((alias) => {
                                const tool = tools.find((x) => x.alias === alias);
                                return (
                                  <span key={alias} className="inline-flex min-w-0 items-center gap-1.5 font-mono text-[12.5px] text-ink">
                                    {tool && <ToolPlate tool={tool} />}
                                    <span className="min-w-0 break-all">{alias}</span>
                                  </span>
                                );
                              })}
                            </div>
                          ) : (
                            <span className="text-[13px] text-dim">{t("unused")}</span>
                          )}
                        </td>
                        <td>
                          <div className="flex justify-end gap-[5px]">
                            <Button
                              variant="outline"
                              size="sm"
                              title={t("replaceTitle")}
                              onClick={() => {
                                setRotating(s.id);
                                setRotateValue("");
                                setBlocked(null);
                                setOpen(false);
                                setError(null);
                              }}
                            >
                              {t("replace")}
                            </Button>
                            <Button
                              variant="outline"
                              size="sm"
                              disabled={busy}
                              onClick={async () => {
                                setBusy(true);
                                try {
                                  await api(`/v1/environments/${slug}/secrets/${s.id}`, { method: "DELETE" });
                                  if (rotating === s.id) closeReplace();
                                  toast(t("deleted"), "ok");
                                  router.refresh();
                                } catch (err) {
                                  setBlocked({ id: s.id, msg: (err as ApiError).message });
                                } finally {
                                  setBusy(false);
                                }
                              }}
                            >
                              {t("delete")}
                            </Button>
                          </div>
                        </td>
                      </tr>
                      {blocked?.id === s.id && (
                        <tr>
                          <td colSpan={5} className="h-auto border-t-0 pb-2.5 pt-0">
                            <ErrorLine>{blocked.msg}</ErrorLine>
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("empty")}</p>
          )}
        </Panel>
        <Panel size="sm" className="min-w-0 min-[1320px]:col-start-2">
          <PanelHead title={t("atCall")} />
          <div className="px-3.5 pb-3 pt-[13px]">
            <div className="relative mx-auto flex max-w-[330px] justify-between">
              {/* The rail marches without a packet: the page does not watch calls. */}
              <Rail size="sm" className="absolute inset-x-[42px] top-[14px]" />
              <Station label={t("flowAgent")}>
                <Pix name="term" />
              </Station>
              <Station label={t("flowVault")} ink>
                <Pix name="lock" />
              </Station>
              {sample ? (
                <div className="relative z-[1] flex w-[84px] flex-col items-center gap-[5px]">
                  <ToolPlate tool={sample} size={34} />
                  <span className="max-w-full truncate text-[12.5px] font-semibold leading-[1.3] text-ink">{sample.label || sample.alias}</span>
                </div>
              ) : (
                <Station label={t("flowTool")}>
                  <Pix name="plug" />
                </Station>
              )}
            </div>
            <span aria-hidden="true" className="mx-auto mt-[3px] block h-2 w-0.5 bg-accent" />
            <p className="m-0 mt-[3px] text-center text-[13px] leading-[1.45] text-dim">{t("flowNote")}</p>
          </div>
        </Panel>
      </div>
    </>
  );
}
