"use client";

import { useLocale, useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { api, ApiError } from "@/lib/api";
import type { OrgWebhook } from "@/lib/types";
import { Button, Chip, Field, Input, Lamp, Panel, PanelHead, Select, ago } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { Check, ErrorLine, PANEL_IN } from "./gateway-bits";

const DEFAULT_EVENTS = ["approval.requested", "tool.denied", "dlp.redacted", "tool.error", "grant.expired", "connect.offline"];

type FormState = {
  id: string;
  name: string;
  kind: string;
  url: string;
  secret: string;
  events: string[];
  enabled: boolean;
};

const blankForm: FormState = {
  id: "",
  name: "",
  kind: "slack",
  url: "",
  secret: "",
  events: ["approval.requested", "tool.denied", "dlp.redacted"],
  enabled: true,
};

/**
 * Organization audit & alert webhooks (Slack, Discord, or HMAC-SHA256 JSON).
 */
export function WebhooksPanel({ initial, availableEvents }: { initial: OrgWebhook[]; availableEvents: string[] }) {
  const t = useTranslations("webhooks");
  const locale = useLocale();
  const router = useRouter();
  const toast = useToast();
  const [form, setForm] = useState<FormState | null>(null);
  const [busy, setBusy] = useState(false);
  const [testingId, setTestingId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const eventsList = availableEvents.length > 0 ? availableEvents : DEFAULT_EVENTS;

  const toggleEvent = (ev: string) => {
    if (!form) return;
    const has = form.events.includes(ev);
    setForm({ ...form, events: has ? form.events.filter((x) => x !== ev) : [...form.events, ev] });
  };

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!form) return;
    setError(null);
    setBusy(true);
    try {
      const body: Record<string, unknown> = {
        name: form.name,
        kind: form.kind,
        url: form.url,
        events: form.events,
        enabled: form.enabled,
      };
      if (form.secret.trim()) body.secret = form.secret.trim();
      if (form.id) {
        await api(`/v1/webhooks/${form.id}`, { method: "PATCH", body });
      } else {
        await api("/v1/webhooks", { method: "POST", body });
      }
      toast(t("saved"), "ok");
      setForm(null);
      router.refresh();
    } catch (err) {
      setError((err as ApiError).message);
    } finally {
      setBusy(false);
    }
  };

  const sendTest = async (h: OrgWebhook) => {
    setTestingId(h.id);
    try {
      const res = await api<{ result: { ok: boolean; statusCode: number; error?: string } }>(`/v1/webhooks/${h.id}/test`, { method: "POST" });
      if (res.result.ok) {
        toast(t("testOk", { code: res.result.statusCode }), "ok");
      } else {
        toast(t("testFailed", { err: res.result.error || `HTTP ${res.result.statusCode}` }), "bad");
      }
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setTestingId(null);
    }
  };

  const remove = async (h: OrgWebhook) => {
    if (!confirm(t("deleteConfirm", { name: h.name }))) return;
    try {
      await api(`/v1/webhooks/${h.id}`, { method: "DELETE" });
      toast(t("deleted"), "ok");
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };

  const toggleEnabled = async (h: OrgWebhook) => {
    try {
      await api(`/v1/webhooks/${h.id}`, { method: "PATCH", body: { enabled: !h.enabled } });
      toast(t("saved"), "ok");
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };

  return (
    <Panel size="sm" className="mt-4">
      <PanelHead
        title={t("title")}
        count={initial.length}
        action={
          <Button size="sm" variant={form ? "outline" : "ink"} onClick={() => setForm(form ? null : { ...blankForm })}>
            {form ? t("cancel") : t("add")}
          </Button>
        }
      />
      <p className="m-0 px-3.5 pt-3 text-[13.5px] leading-[1.5] text-text">{t("help")}</p>

      {form && (
        <form className="mt-3 border-t-[1.5px] border-ink bg-ground/40" style={PANEL_IN} onSubmit={(e) => void save(e)}>
          <div className="grid gap-3.5 px-3.5 py-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 220px), 1fr))" }}>
            <Field label={t("name")} htmlFor="wh-name">
              <Input id="wh-name" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="Security Slack" required />
            </Field>
            <Field label={t("format")} htmlFor="wh-kind">
              <Select id="wh-kind" value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value })}>
                <option value="slack">Slack (Incoming Webhook)</option>
                <option value="discord">Discord Webhook</option>
                <option value="generic">{t("formatGeneric")}</option>
              </Select>
            </Field>
            <Field label={t("url")} htmlFor="wh-url" className="col-span-full">
              <Input id="wh-url" mono value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} placeholder="https://hooks.slack.com/services/..." required />
            </Field>
            {form.kind === "generic" && (
              <Field label={t("secret")} htmlFor="wh-secret" hint={form.id ? t("secretKeepHint") : t("secretHint")} className="col-span-full">
                <Input id="wh-secret" mono type="password" value={form.secret} onChange={(e) => setForm({ ...form, secret: e.target.value })} placeholder="whsec_..." autoComplete="off" />
              </Field>
            )}
            <div className="col-span-full">
              <div className="mb-1.5 text-[13px] font-semibold text-ink">{t("events")}</div>
              <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                {eventsList.map((ev) => (
                  <Check key={ev} checked={form.events.includes(ev)} onChange={() => toggleEvent(ev)}>
                    <span className="font-mono text-[12px]">{ev}</span>
                  </Check>
                ))}
              </div>
            </div>
            {error && <ErrorLine className="col-span-full">{error}</ErrorLine>}
          </div>
          <div className="flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5">
            <Button type="submit" disabled={busy}>
              {busy ? "…" : t("save")}
            </Button>
            <Button type="button" variant="outline" onClick={() => setForm(null)}>
              {t("cancel")}
            </Button>
          </div>
        </form>
      )}

      {initial.length === 0 && !form ? (
        <p className="m-0 px-3.5 pb-4 pt-2 text-[13px] text-dim">{t("empty")}</p>
      ) : (
        <ul className="m-0 mt-3 list-none p-0">
          {initial.map((h) => {
            const healthy = h.lastStatus != null && h.lastStatus >= 200 && h.lastStatus < 300;
            return (
              <li key={h.id} className="px-rule flex flex-wrap items-start justify-between gap-3 px-3.5 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <Lamp tone={!h.enabled ? "off" : h.lastSentAt == null ? "off" : healthy ? "good" : "bad"} />
                    <span className="font-semibold text-ink">{h.name}</span>
                    <Chip>{h.kind === "slack" ? "Slack" : h.kind === "discord" ? "Discord" : "HMAC JSON"}</Chip>
                    {!h.enabled && <Chip tone="warn">{t("disabled")}</Chip>}
                    {h.hasSecret && <Chip tone="blue">HMAC-SHA256</Chip>}
                  </div>
                  <div className="mt-1 truncate font-mono text-[12px] text-dim" title={h.url}>
                    {h.url}
                  </div>
                  <div className="mt-1.5 flex flex-wrap gap-1.5">
                    {h.events.map((ev) => (
                      <span key={ev} className="rounded bg-ground px-1.5 py-0.5 font-mono text-[11px] text-text">
                        {ev}
                      </span>
                    ))}
                  </div>
                  {h.lastSentAt && (
                    <div className="mt-1.5 text-[12px] text-dim" suppressHydrationWarning>
                      {healthy ? t("lastOk", { code: h.lastStatus ?? 200, when: ago(h.lastSentAt, locale) }) : t("lastErr", { err: h.lastError || `HTTP ${h.lastStatus ?? 0}`, when: ago(h.lastSentAt, locale) })}
                    </div>
                  )}
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Button size="sm" variant="outline" disabled={testingId === h.id} onClick={() => void sendTest(h)}>
                    {testingId === h.id ? "…" : t("test")}
                  </Button>
                  <Button size="sm" variant="outline" onClick={() => void toggleEnabled(h)}>
                    {h.enabled ? t("disable") : t("enable")}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      setForm({
                        id: h.id,
                        name: h.name,
                        kind: h.kind,
                        url: h.url,
                        secret: "",
                        events: h.events,
                        enabled: h.enabled,
                      })
                    }
                  >
                    {t("edit")}
                  </Button>
                  <Button size="sm" variant="outline" onClick={() => void remove(h)}>
                    {t("delete")}
                  </Button>
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </Panel>
  );
}
