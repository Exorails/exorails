"use client";

import { useLocale, useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { useEffect, useState, useSyncExternalStore } from "react";
import { api, ApiError } from "@/lib/api";
import { webLink } from "@/lib/locale";
import type { Account, EnvView } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Field, Input, Lamp, Panel, PanelHead, Rail, Select, Textarea } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { AllowedIPsSetting } from "./allowed-ips-setting";
import { AuthPolicySetting } from "./auth-policy-setting";
import { ConnectAgent } from "./connect-agent";
import { EnvUrlCard } from "./env-url-card";
import { Check } from "./gateway-bits";
import { KeyExpirySetting } from "./key-expiry-setting";
import { recallToken } from "./token-store";
import { ToolPlate } from "./tool-icon";

const noop = () => () => {};

/**
 * The viewer's own accounts for the tools this gateway reads with each
 * person's account (mail, calendars, personal files): connect one, add
 * another, reconnect a lapsed one, disconnect.
 */
function MyAccounts({ slug, gateway, accounts }: { slug: string; gateway: string; accounts: Account[] }) {
  const t = useTranslations("connectPanel.accounts");
  const toast = useToast();
  const router = useRouter();
  const back = `/gateways/${slug}/connect`;
  const connect = async (toolId: string, opt: { another?: boolean; grant?: string } = {}) => {
    try {
      const r = await api<{ authorizeUrl: string }>(`/v1/environments/${slug}/connections/${toolId}`, { method: "POST", body: { returnTo: back, ...opt } });
      window.location.assign(r.authorizeUrl);
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  const disconnect = async (acc: Account, grantId?: string, address?: string) => {
    if (!window.confirm(t("disconnectConfirm", { account: address || acc.label, gateway }))) return;
    try {
      await api(`/v1/environments/${slug}/connections/${acc.toolId}${grantId ? `?grant=${encodeURIComponent(grantId)}` : ""}`, { method: "DELETE" });
      toast(t("disconnected", { account: address || acc.label }), "ok");
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  const stateText = (status: Account["status"]) => (status === "expired" ? t("expired") : status === "scopes" ? t("scopes") : status === "missing" ? t("missing") : "");
  return (
    <Panel size="sm" id="accounts" className="mt-[22px] scroll-mt-8 max-md:scroll-mt-[76px]">
      <PanelHead title={t("title")} count={accounts.length} />
      <p className="m-0 max-w-[86ch] px-3.5 pb-3 pt-3 text-[13.5px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
        {t("help")}
      </p>
      <ul className="m-0 list-none p-0">
        {accounts.map((acc) => {
          const list = acc.accounts ?? [];
          return (
            <li key={acc.toolId} className="px-rule grid gap-x-4 gap-y-2 px-3.5 py-2.5 min-[1000px]:grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)_190px] min-[1000px]:items-start">
              <div className="flex min-w-0 items-center gap-2.5">
                <ToolPlate tool={{ id: acc.toolId, alias: acc.alias, label: acc.label, catalogId: acc.catalogId }} />
                <span className="min-w-0 truncate text-[14px] font-semibold text-ink">{acc.label || acc.alias}</span>
              </div>
              <div className="grid min-w-0 gap-1.5 min-[1000px]:pt-[3px]">
                {list.length === 0 && (
                  <span className="flex items-center gap-2 text-[13px] leading-5 text-dim">
                    <Lamp tone="off" />
                    {t("none")}
                  </span>
                )}
                {list.map((a) => (
                  <div key={a.grantId} className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
                    <span className="flex min-w-0 items-center gap-2">
                      <Lamp tone={a.status === "connected" ? "good" : "warn"} />
                      <span className="min-w-0 truncate font-mono text-[12.5px] leading-5 text-ink">{a.account || t("connected")}</span>
                    </span>
                    {a.status !== "connected" && <span className="text-[12.5px] font-medium text-warn">{stateText(a.status)}</span>}
                    {a.status !== "connected" && (
                      <Button size="sm" onClick={() => connect(acc.toolId, { grant: a.grantId })}>
                        {t("reconnect")}
                      </Button>
                    )}
                    <Button variant="outline" size="sm" onClick={() => disconnect(acc, a.grantId, a.account)}>
                      {t("disconnect")}
                    </Button>
                  </div>
                ))}
              </div>
              <Button variant={list.length ? "outline" : "ink"} size="sm" className="justify-self-start min-[1000px]:justify-self-end" onClick={() => connect(acc.toolId, list.length ? { another: true } : {})}>
                {list.length ? t("addAnother") : t("connect")}
              </Button>
            </li>
          );
        })}
      </ul>
    </Panel>
  );
}

/** Connect your agent: the gateway URL, the client snippets, the access settings, the viewer's own accounts. */
export function ConnectPanel({ view, mcpUrl, accounts, admin, connected, oauthError }: { view: EnvView; mcpUrl: string; accounts: Account[]; admin: boolean; connected: string | null; oauthError: string | null }) {
  const t = useTranslations("connectPanel");
  const locale = useLocale();
  const env = view.environment;
  const router = useRouter();
  const toast = useToast();
  const stored = useSyncExternalStore(
    noop,
    () => recallToken(env.id),
    () => null,
  );
  const token = view.token ?? stored;
  const initialDlp = env.dlpConfig ?? { secrets: true, creditCards: true, ibans: true, emails: false, customPatterns: [], mode: "redact" as const };
  const [settings, setSettings] = useState({
    toolPrefixMode: env.toolPrefixMode,
    callTimeoutMs: env.callTimeoutMs,
    logArguments: env.logArguments,
    authPolicy: env.authPolicy ?? "url",
    allowedCidrs: env.allowedCidrs ?? [],
    keyTtlDays: env.keyTtlDays ?? 90,
    dlpEnabled: Boolean(env.dlpEnabled),
    dlpSecrets: initialDlp.secrets ?? true,
    dlpCreditCards: initialDlp.creditCards ?? true,
    dlpIbans: initialDlp.ibans ?? true,
    dlpEmails: Boolean(initialDlp.emails),
    dlpMode: (initialDlp.mode === "block" ? "block" : "redact") as "redact" | "block",
    dlpCustom: (initialDlp.customPatterns ?? []).join("\n"),
  });
  const [saving, setSaving] = useState(false);
  const [fieldError, setFieldError] = useState<{ field?: string; msg: string } | null>(null);
  // Back from a provider after connecting one's own account.
  useEffect(() => {
    if (connected) toast(t("connectedToast", { name: connected }), "ok");
    if (oauthError) toast(oauthError, "bad");
  }, [connected, oauthError, toast, t]);
  return (
    <>
      <p className="m-0 mt-5 max-w-[86ch] text-[14px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
        {t("help")}
      </p>
      {view.urlMasked ? (
        <>
          <div className="mt-4">
            <EnvUrlCard envId={env.id} publicId={env.publicId} slug={env.slug} mcpUrl={mcpUrl} urlMasked={view.urlMasked} freshToken={view.token ?? null} policy={env.authPolicy ?? "url"} />
          </div>
          {/* Agents call the URL: the rail runs from the snippets up to it, clear of the card's shadow. */}
          <Rail vertical size="sm" back className="ml-[30px] mt-1 h-6" />
          <ConnectAgent view={view} mcpUrl={mcpUrl} token={token} />
        </>
      ) : (
        <Panel size="sm" className="mt-4 px-[18px] py-4 text-[14px] leading-[1.5] text-text">
          {t("notListed")}
        </Panel>
      )}

      {accounts.length > 0 && <MyAccounts slug={env.slug} gateway={env.name} accounts={accounts} />}

      {admin && (
        <Panel size="sm" id="settings" className="mt-[22px] scroll-mt-8 max-md:scroll-mt-[76px]">
          <PanelHead title={t("gateway")} />
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setSaving(true);
              setFieldError(null);
              try {
                await api(`/v1/environments/${env.slug}`, {
                  method: "PATCH",
                  body: {
                    toolPrefixMode: settings.toolPrefixMode,
                    callTimeoutMs: settings.callTimeoutMs,
                    logArguments: settings.logArguments,
                    authPolicy: settings.authPolicy,
                    keyTtlDays: settings.keyTtlDays,
                    allowedCidrs: settings.allowedCidrs.map((s) => s.trim()).filter(Boolean),
                    dlpEnabled: settings.dlpEnabled,
                    dlpConfig: {
                      secrets: settings.dlpSecrets,
                      creditCards: settings.dlpCreditCards,
                      ibans: settings.dlpIbans,
                      emails: settings.dlpEmails,
                      mode: settings.dlpMode,
                      customPatterns: settings.dlpCustom
                        .split("\n")
                        .map((s) => s.trim())
                        .filter(Boolean),
                    },
                  },
                });
                toast(t("saved"), "ok");
                router.refresh();
              } catch (err) {
                const ae = err as ApiError;
                setFieldError({ field: ae.field, msg: ae.message });
                toast(ae.message, "bad");
              } finally {
                setSaving(false);
              }
            }}
          >
            <div className="grid max-w-[760px] gap-4 px-3.5 pb-4 pt-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 200px), 1fr))" }}>
              <Field label={t("prefix")} hint={t("prefixHint")} htmlFor="gateway-prefix">
                <Select id="gateway-prefix" value={settings.toolPrefixMode} onChange={(e) => setSettings({ ...settings, toolPrefixMode: e.target.value })}>
                  <option value="auto">{t("prefixAuto")}</option>
                  <option value="always">{t("prefixAlways")}</option>
                  <option value="never">{t("prefixNever")}</option>
                </Select>
              </Field>
              <Field label={t("timeout")} htmlFor="gateway-timeout">
                <Input id="gateway-timeout" mono type="number" min={1000} step={1000} value={settings.callTimeoutMs} onChange={(e) => setSettings({ ...settings, callTimeoutMs: Number(e.target.value) })} />
              </Field>
              <Check className="col-span-full" checked={settings.logArguments} onChange={(e) => setSettings({ ...settings, logArguments: e.target.checked })}>
                {t("logArguments")}
              </Check>
            </div>
            <div className="px-rule px-3.5 pb-4 pt-3">
              <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
                <div className="eyebrow">{t("access")}</div>
                <a href={webLink("/docs/access", locale)} target="_blank" rel="noreferrer" className="px-panel-action">
                  {t("securing")}
                  <Pix name="arrow" />
                </a>
              </div>
              <div className="mt-3 grid max-w-[760px] gap-4" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 200px), 1fr))" }}>
                <AuthPolicySetting value={settings.authPolicy} onChange={(authPolicy) => setSettings({ ...settings, authPolicy })} initial={env.authPolicy ?? "url"} />
                <KeyExpirySetting value={settings.keyTtlDays} onChange={(keyTtlDays) => setSettings({ ...settings, keyTtlDays })} keyExpiresAt={view.keyExpiresAt ?? null} />
                <AllowedIPsSetting value={settings.allowedCidrs} onChange={(allowedCidrs) => setSettings({ ...settings, allowedCidrs })} error={fieldError?.field === "allowedCidrs" ? fieldError.msg : null} />
              </div>
            </div>
            <div className="px-rule px-3.5 pb-4 pt-3">
              <div className="eyebrow">{t("dlp.eyebrow")}</div>
              <p className="m-0 mt-1 max-w-[78ch] text-[13px] leading-[1.5] text-text">{t("dlp.help")}</p>
              <div className="mt-3 grid max-w-[760px] gap-3">
                <Check checked={settings.dlpEnabled} onChange={(e) => setSettings({ ...settings, dlpEnabled: e.target.checked })}>
                  {t("dlp.enable")}
                </Check>
                {settings.dlpEnabled && (
                  <div className="grid gap-3 rounded-lg border-[1.5px] border-ink/25 bg-ground/50 p-3">
                    <Field label={t("dlp.mode")} htmlFor="dlp-mode" className="max-w-[300px]">
                      <Select id="dlp-mode" value={settings.dlpMode} onChange={(e) => setSettings({ ...settings, dlpMode: e.target.value as "redact" | "block" })}>
                        <option value="redact">{t("dlp.modeRedact")}</option>
                        <option value="block">{t("dlp.modeBlock")}</option>
                      </Select>
                    </Field>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <Check checked={settings.dlpSecrets} onChange={(e) => setSettings({ ...settings, dlpSecrets: e.target.checked })}>
                        {t("dlp.secrets")}
                      </Check>
                      <Check checked={settings.dlpCreditCards} onChange={(e) => setSettings({ ...settings, dlpCreditCards: e.target.checked })}>
                        {t("dlp.creditCards")}
                      </Check>
                      <Check checked={settings.dlpIbans} onChange={(e) => setSettings({ ...settings, dlpIbans: e.target.checked })}>
                        {t("dlp.ibans")}
                      </Check>
                      <Check checked={settings.dlpEmails} onChange={(e) => setSettings({ ...settings, dlpEmails: e.target.checked })}>
                        {t("dlp.emails")}
                      </Check>
                    </div>
                    <Field label={t("dlp.custom")} htmlFor="dlp-custom" hint={t("dlp.customHint")} error={fieldError?.field === "dlpConfig" ? fieldError.msg : null}>
                      <Textarea id="dlp-custom" className="font-mono" rows={3} value={settings.dlpCustom} onChange={(e) => setSettings({ ...settings, dlpCustom: e.target.value })} placeholder={"INTERNAL-[0-9]{6}\nPROJ_SECRET_[A-Z0-9]+"} />
                    </Field>
                  </div>
                )}
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5">
              <Button type="submit" disabled={saving}>
                {saving ? t("saving") : t("save")}
              </Button>
            </div>
          </form>
        </Panel>
      )}
    </>
  );
}
