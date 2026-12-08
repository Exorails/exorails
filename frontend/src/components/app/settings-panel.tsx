"use client";

import { useLocale, useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import type { SessionRow, Token } from "@/app/console/(app)/settings/page";
import { api, ApiError } from "@/lib/api";
import { API_URL } from "@/lib/config";
import { clearLocaleCookie, isLocale, setLocaleCookie, webLink } from "@/lib/locale";
import type { Session } from "@/lib/server-api";
import { CopyButton } from "@/components/ui/copy-button";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Input, Lamp, Panel, PanelHead, Select, ago, fmtDate } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { HEADS, PANEL_IN } from "./gateway-bits";
import { PanelRow } from "./panel-bits";

const BODY = "px-3.5 pb-3.5 pt-3";
const HELP = "m-0 text-[13.5px] leading-[1.5] text-text";

/** Asks for a password or an authenticator code, then runs the action. */
export function SudoGate({ user, onDone, children }: { user: Session["user"]; onDone: () => void; children: React.ReactNode }) {
  const t = useTranslations("settings.sudo");
  const [value, setValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  return (
    <form
      className="grid max-w-[420px] gap-3 rounded-lg border-[1.5px] border-ink bg-paper p-3.5 shadow-[3px_3px_0_var(--accent)]"
      style={PANEL_IN}
      onSubmit={async (e) => {
        e.preventDefault();
        try {
          await api("/v1/auth/sudo", { method: "POST", body: user.totpEnabled ? { code: value } : { password: value } });
          onDone();
        } catch (err) {
          setError((err as ApiError).message);
        }
      }}
    >
      <div className="flex items-start gap-2.5 text-[13.5px] leading-[1.5] text-ink">
        <Pix name="lock" scale={1} className="mt-[4px] text-accent" />
        <span className="min-w-0">{children}</span>
      </div>
      <Field label={user.totpEnabled ? t("code") : t("password")} htmlFor="sudo-value" error={error}>
        <Input id="sudo-value" mono={user.totpEnabled} type={user.totpEnabled ? "text" : "password"} value={value} onChange={(e) => setValue(e.target.value)} autoComplete={user.totpEnabled ? "one-time-code" : "current-password"} autoFocus />
      </Field>
      <Button type="submit" className="justify-self-start">
        {t("confirm")}
      </Button>
    </form>
  );
}

const PROVIDERS = [
  ["google", "Google Workspace"],
  ["microsoft", "Microsoft"],
  ["github", "GitHub"],
] as const;

/**
 * The person's own settings: profile, language, password, sign-in methods,
 * two-factor authentication, API tokens, sessions, advertising, and the
 * deletion of the account.
 */
export function SettingsPanel({ session, tokens, sessions, linked, error, sudoOK }: { session: Session; tokens: Token[]; sessions: SessionRow[]; linked: string | null; error: string | null; sudoOK: boolean }) {
  const t = useTranslations("settings");
  const locale = useLocale();
  const router = useRouter();
  const toast = useToast();
  const user = session.user;
  const [name, setName] = useState(user.name);
  const [email, setEmail] = useState(user.email);
  const [lang, setLang] = useState(user.locale ?? "");
  const [enroll, setEnroll] = useState<{ secret: string; otpauthUrl: string; qr?: string } | null>(null);
  const [code, setCode] = useState("");
  const [pat, setPat] = useState<string | null>(null);
  const [patName, setPatName] = useState("CLI");
  const [gate, setGate] = useState<"delete" | "totp" | null>(null);
  const [oidcCfg, setOidcCfg] = useState<{ oidc?: boolean; oidcName?: string }>({});

  useEffect(() => {
    api<{ oidc?: boolean; oidcName?: string }>("/v1/config").then(setOidcCfg).catch(() => {});
  }, []);

  useEffect(() => {
    if (linked) toast(t("linkedToast", { provider: linked }), "ok");
    if (error) toast(error, "bad");
  }, [linked, error, toast, t]);

  const run = async (fn: () => Promise<unknown>, msg: string) => {
    try {
      await fn();
      toast(msg, "ok");
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };

  // The language is saved on the account and copied into the browser at once.
  const pickLanguage = async (value: string) => {
    setLang(value);
    try {
      await api("/v1/me", { method: "PATCH", body: { locale: value } });
      if (isLocale(value)) setLocaleCookie(value);
      else clearLocaleCookie();
      toast(t("languageSaved"), "ok");
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };

  return (
    <>
      <div className="mt-4 grid items-start gap-4 min-[1100px]:grid-cols-2">
        <div className="grid min-w-0 gap-4">
          <Panel size="sm">
            <PanelHead title={t("profile")} />
            <form
              className={`grid gap-3 ${BODY}`}
              onSubmit={(e) => {
                e.preventDefault();
                void run(() => api("/v1/me", { method: "PATCH", body: { name, email } }), email !== user.email ? t("savedEmail") : t("saved"));
              }}
            >
              <Field label={t("name")} htmlFor="profile-name">
                <Input id="profile-name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="name" />
              </Field>
              <Field label={t("email")} htmlFor="profile-email" hint={user.emailVerified ? undefined : t("notConfirmed")}>
                <Input id="profile-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="email" />
              </Field>
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                <Button type="submit">{t("save")}</Button>
                {!user.emailVerified && (
                  <Button variant="link" onClick={() => run(() => api("/v1/auth/verify/resend", { method: "POST" }), t("confirmationSent"))}>
                    {t("resend")}
                  </Button>
                )}
              </div>
            </form>
          </Panel>

          <Panel size="sm">
            <PanelHead title={t("language")} />
            <div className={BODY}>
              <Field hint={t("languageHint")}>
                <Select aria-label={t("language")} value={lang} onChange={(e) => void pickLanguage(e.target.value)} className="max-w-[320px]">
                  <option value="">{t("langBrowser")}</option>
                  <option value="en">English</option>
                  <option value="fr">Français</option>
                </Select>
              </Field>
            </div>
          </Panel>

          <Panel size="sm">
            <PanelHead title={t("password")} />
            <PanelRow first roomy>
              <span className="min-w-0 flex-1 basis-[220px] text-[13.5px] leading-[1.5] text-text">{t("passwordHelp")}</span>
              <Button variant="outline" onClick={() => run(() => api("/v1/auth/password/reset", { method: "POST", body: { email: user.email } }), t("passwordEmailed"))}>
                {t("changePassword")}
              </Button>
            </PanelRow>
          </Panel>

          <Panel size="sm">
            <PanelHead title={t("signIn")} />
            {[
              ...PROVIDERS,
              ...(oidcCfg.oidc || session.identities.includes("oidc") ? ([["oidc", oidcCfg.oidcName || "SSO"]] as const) : []),
            ].map(([p, label], i) => (
              <PanelRow key={p} first={i === 0}>
                <span className="font-semibold text-ink">{label}</span>
                {session.identities.includes(p) ? (
                  <Chip tone="good">
                    <span className="inline-block first-letter:uppercase">{t("linked")}</span>
                  </Chip>
                ) : (
                  <a href={`${API_URL}/v1/auth/${p}?next=/settings`} className="px-link text-[13px]">
                    {t("link")}
                  </a>
                )}
              </PanelRow>
            ))}
          </Panel>
        </div>

        <div className="grid min-w-0 gap-4">
          <Panel size="sm">
            <PanelHead title={t("twoFactor")} action={user.totpEnabled ? <Pix name="shield" scale={1} className="text-good" /> : undefined} />
            {user.totpEnabled ? (
              <div className={`grid gap-3 ${BODY}`}>
                <p className={HELP}>{t("enabled", { staff: user.isStaff ? t("mandatoryStaff") : "" })}</p>
                {!user.isStaff &&
                  (gate === "totp" && !sudoOK ? (
                    <SudoGate user={user} onDone={() => run(() => api("/v1/auth/totp/disable", { method: "POST" }), t("disabled"))}>
                      {t("confirmOff")}
                    </SudoGate>
                  ) : (
                    <Button variant="outline" className="justify-self-start" onClick={() => (sudoOK ? run(() => api("/v1/auth/totp/disable", { method: "POST" }), t("disabled")) : setGate("totp"))}>
                      {t("turnOff")}
                    </Button>
                  ))}
              </div>
            ) : enroll ? (
              <div className={`grid gap-3.5 ${BODY}`} style={PANEL_IN}>
                <p className={HELP}>{t("scan")}</p>
                <div className="flex flex-wrap items-start gap-3.5">
                  {enroll.qr && (
                    // eslint-disable-next-line @next/next/no-img-element
                    <img src={enroll.qr} alt={t("qrAlt")} width={152} height={152} className="flex-none rounded-md border-[1.5px] border-ink bg-white" style={{ imageRendering: "pixelated" }} />
                  )}
                  <div className="min-w-0 flex-1 basis-[200px]">
                    <div className={`mb-1.5 ${HEADS}`}>{t("secretKey")}</div>
                    <div className="break-all font-mono text-[13.5px] leading-[1.5] text-ink">{enroll.secret}</div>
                    <div className="mt-2.5 flex flex-wrap items-center gap-x-3.5 gap-y-2">
                      <CopyButton text={enroll.secret} label={t("copyKey")} size="sm" />
                      <a href={enroll.otpauthUrl} className="px-link text-[13px]">
                        {t("openAuth")}
                      </a>
                    </div>
                  </div>
                </div>
                <form
                  className="flex flex-wrap items-end gap-2.5"
                  onSubmit={async (e) => {
                    e.preventDefault();
                    try {
                      await api("/v1/auth/totp/confirm", { method: "POST", body: { code } });
                      setEnroll(null);
                      toast(t("on"), "ok");
                      router.refresh();
                    } catch (err) {
                      toast((err as ApiError).message, "bad");
                    }
                  }}
                >
                  <Field label={t("code")} htmlFor="totp-code" className="w-40">
                    <Input id="totp-code" mono value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))} inputMode="numeric" autoComplete="one-time-code" placeholder="123456" />
                  </Field>
                  <Button type="submit" className="min-h-[34px]" disabled={code.length !== 6}>
                    {t("confirm")}
                  </Button>
                  <Button variant="outline" className="min-h-[34px]" onClick={() => setEnroll(null)}>
                    {t("cancel")}
                  </Button>
                </form>
              </div>
            ) : (
              <PanelRow first roomy>
                <span className="min-w-0 flex-1 basis-[220px] text-[13.5px] leading-[1.5] text-text">
                  {t("enableHelp")}
                  {user.isStaff ? t("requiredAdmin") : ""}
                </span>
                <Button
                  variant="outline"
                  onClick={async () => {
                    try {
                      setEnroll(await api<{ secret: string; otpauthUrl: string }>("/v1/auth/totp/enroll", { method: "POST" }));
                    } catch (err) {
                      toast((err as ApiError).message, "bad");
                    }
                  }}
                >
                  {t("enable")}
                </Button>
              </PanelRow>
            )}
          </Panel>

          <Panel size="sm">
            <PanelHead title={t("apiToken")} count={tokens.length > 0 ? tokens.length : undefined} />
            <p className={`${HELP} px-3.5 pt-3`}>{t("apiHelp")}</p>
            {pat && (
              <div className="px-3.5 pt-3" style={PANEL_IN}>
                <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-lg border-[1.5px] border-ink bg-paper px-3 py-2 shadow-[3px_3px_0_var(--accent)]">
                  <span className="min-w-0 break-all font-mono text-[13px] text-ink">{pat}</span>
                  <CopyButton text={pat} size="sm" />
                </div>
                <p className="m-0 mt-2.5 flex items-baseline gap-1.5 text-[12.5px] font-medium leading-[1.45] text-ink">
                  <Lamp tone="warn" />
                  <span className="min-w-0">{t("copyNow")}</span>
                </p>
              </div>
            )}
            {tokens.length > 0 && (
              <ul className="px-rule m-0 mt-3 list-none p-0">
                {tokens.map((tk, i) => (
                  <li key={tk.id}>
                    <PanelRow first={i === 0}>
                      <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
                        <span className="font-semibold text-ink">{tk.name}</span>
                        <span className="font-mono text-[12px] text-dim">{tk.prefix}</span>
                      </span>
                      <span className="flex items-center gap-3 text-[13px] text-dim">
                        <span className="tabular-nums" suppressHydrationWarning>
                          {ago(tk.lastUsedAt, locale)}
                        </span>
                        <Button variant="outline" size="sm" onClick={() => run(() => api(`/v1/tokens/${tk.id}`, { method: "DELETE" }), t("revoked"))}>
                          {t("revoke")}
                        </Button>
                      </span>
                    </PanelRow>
                  </li>
                ))}
              </ul>
            )}
            <form
              className={`flex flex-wrap items-end gap-2.5 ${tokens.length > 0 ? "px-rule" : ""} ${BODY}`}
              onSubmit={async (e) => {
                e.preventDefault();
                try {
                  const res = await api<{ value: string }>("/v1/tokens", { method: "POST", body: { name: patName } });
                  setPat(res.value);
                  router.refresh();
                } catch (err) {
                  toast((err as ApiError).message, "bad");
                }
              }}
            >
              <Field label={t("tokenName")} htmlFor="token-name" className="w-48 max-w-full">
                <Input id="token-name" value={patName} onChange={(e) => setPatName(e.target.value)} />
              </Field>
              <Button type="submit" variant="outline" className="min-h-[34px]">
                {tokens.length ? t("generateNew") : t("generate")}
              </Button>
            </form>
          </Panel>

          <Panel size="sm">
            <PanelHead title={t("sessions")} count={sessions.length > 0 ? sessions.length : undefined} />
            <ul className="m-0 list-none p-0">
              {sessions.map((s, i) => (
                <li key={s.id}>
                  <PanelRow first={i === 0}>
                    <span className="flex min-w-0 flex-1 basis-[200px] items-center gap-2">
                      {s.current && <Chip tone="blue">{t("thisDevice")}</Chip>}
                      <span className="min-w-0 truncate text-[13px] text-text" title={s.ua ?? undefined}>
                        {s.ua?.slice(0, 60) ?? t("unknownBrowser")}
                      </span>
                    </span>
                    <span className="whitespace-nowrap font-mono text-[12px] text-dim" suppressHydrationWarning>
                      {s.ip ?? ""} · {ago(s.lastSeenAt, locale)}
                    </span>
                  </PanelRow>
                </li>
              ))}
            </ul>
            {sessions.length > 1 && (
              <div className="px-rule px-3.5 py-3">
                <Button variant="outline" onClick={() => run(() => api("/v1/me/sessions/revoke", { method: "POST" }), t("otherSignedOut"))}>
                  {t("signOutOthers")}
                </Button>
              </div>
            )}
          </Panel>
        </div>
      </div>

      <Panel size="sm" className="mt-4">
        <PanelHead title={t("deleteAccount")} action={<Pix name="warn" className="text-bad" />} />
        {gate === "delete" && !sudoOK ? (
          <div className={BODY}>
            <SudoGate
              user={user}
              onDone={async () => {
                if (!confirm(t("deleteConfirm"))) return;
                await api("/v1/me", { method: "DELETE" });
                window.location.assign(webLink("/", locale));
              }}
            >
              {t("deleteGate")}
            </SudoGate>
          </div>
        ) : (
          <PanelRow first roomy>
            <span className="min-w-0 flex-1 basis-[280px] text-[13.5px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
              {t("deleteHelp")}
            </span>
            <Button
              variant="outline"
              className="border-bad text-bad"
              onClick={async () => {
                if (!sudoOK) return setGate("delete");
                if (!confirm(t("deleteConfirm"))) return;
                try {
                  await api("/v1/me", { method: "DELETE" });
                  window.location.assign(webLink("/", locale));
                } catch (err) {
                  toast((err as ApiError).message, "bad");
                }
              }}
            >
              {t("deleteAccount")}
            </Button>
          </PanelRow>
        )}
      </Panel>
      <p className="m-0 mt-4 flex items-center gap-2 text-[13px] text-dim">
        <Pix name="clock" scale={1} />
        {t("memberSince", { date: fmtDate(user.createdAt, locale) })}
      </p>
    </>
  );
}
