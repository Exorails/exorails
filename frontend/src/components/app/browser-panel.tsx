"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Lamp, LinkButton, Meter, Panel, PanelHead, Textarea, ago } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { api, ApiError } from "@/lib/api";
import {
  BROWSER_MCP_TOOLS,
  fmtBytes,
  fmtHoursMinutes,
  type BrowserMode,
  type BrowserPolicyMode,
  type BrowserViewerAccess,
  type EnvBrowserStatus,
} from "@/lib/browser";
import { money } from "@/lib/plans";
import { Pick } from "./gateway-bits";
import { Notice } from "./notice";
import { PanelNote, PanelRow } from "./panel-bits";

function parseDomains(raw: string): string[] {
  return raw
    .split(/[\n,\s]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

/**
 * Isolated Chrome browser controls for a gateway: plan / add-on gating, live
 * session open/sleep/reset, personal vs shared mode, domain policy, and MCP
 * tool reference.
 */
export function BrowserPanel({
  slug,
  status,
  isOwner,
  checkoutState,
}: {
  slug: string;
  status: EnvBrowserStatus;
  isOwner: boolean;
  checkoutState: string | null;
}) {
  const t = useTranslations("browser");
  const locale = useLocale();
  const tag = locale === "fr" ? "fr-FR" : "en-GB";
  const date = (iso: string) => new Date(iso).toLocaleDateString(tag, { day: "numeric", month: "short", year: "numeric" });
  const router = useRouter();
  const toast = useToast();

  const { entitlement: ent, settings, profile, canOpen, canManage, canReset } = status;
  const cur = ent.currency || "usd";
  const fmt = (cents: number) => money(cents, cur, locale);

  const [busy, setBusy] = useState<string | null>(null);
  const [fallbackUrl, setFallbackUrl] = useState<string | null>(null);
  const [confirmReset, setConfirmReset] = useState(false);

  // Access & isolation mode form state
  const [mode, setMode] = useState<BrowserMode>(settings.mode);
  const [viewerAccess, setViewerAccess] = useState<BrowserViewerAccess>(settings.sharedViewerAccess);

  // Domain policy form state
  const [policyMode, setPolicyMode] = useState<BrowserPolicyMode>(settings.policyMode);
  const [domainsText, setDomainsText] = useState<string>((settings.policyDomains ?? []).join("\n"));

  const modeDirty = mode !== settings.mode || viewerAccess !== settings.sharedViewerAccess;
  const parsedDomains = parseDomains(domainsText);
  const policyDirty =
    policyMode !== settings.policyMode ||
    parsedDomains.join("\n") !== (settings.policyDomains ?? []).join("\n");

  const run = async (key: string, fn: () => Promise<void>, okMsg?: string) => {
    setBusy(key);
    try {
      await fn();
      if (okMsg) toast(okMsg, "ok");
      router.refresh();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : t("errors.generic"), "bad");
    } finally {
      setBusy(null);
    }
  };

  const toggleEnabled = () =>
    run(
      "toggle",
      async () => {
        await api(`/v1/environments/${slug}/browser`, {
          method: "PUT",
          body: { enabled: !settings.enabled },
        });
      },
      settings.enabled ? t("toasts.disabled") : t("toasts.enabled"),
    );

  const openBrowser = async () => {
    setFallbackUrl(null);
    const w = window.open("about:blank", "_blank");
    setBusy("open");
    try {
      const res = await api<{ url: string; expiresAt: string; profileId: string }>(`/v1/environments/${slug}/browser/open`, {
        method: "POST",
      });
      const url = new URL(res.url);
      if (url.protocol !== "https:" && url.protocol !== "http:") throw new Error("bad url");
      if (w) {
        w.opener = null;
        w.location.href = url.toString();
      } else {
        setFallbackUrl(url.toString());
      }
      router.refresh();
    } catch (err) {
      w?.close();
      toast(err instanceof ApiError ? err.message : t("errors.openFailed"), "bad");
    } finally {
      setBusy(null);
    }
  };

  const hibernate = () =>
    run(
      "hibernate",
      async () => {
        await api(`/v1/environments/${slug}/browser/hibernate`, { method: "POST" });
      },
      t("toasts.hibernated"),
    );

  const resetSession = () =>
    run(
      "reset",
      async () => {
        await api(`/v1/environments/${slug}/browser/reset`, { method: "POST" });
        setConfirmReset(false);
      },
      t("toasts.reset"),
    );

  const saveAccess = () =>
    run(
      "access",
      async () => {
        await api(`/v1/environments/${slug}/browser`, {
          method: "PUT",
          body: { mode, sharedViewerAccess: viewerAccess },
        });
      },
      t("toasts.saved"),
    );

  const savePolicy = () =>
    run(
      "policy",
      async () => {
        await api(`/v1/environments/${slug}/browser`, {
          method: "PUT",
          body: { policyMode, policyDomains: policyMode === "open" ? [] : parsedDomains },
        });
      },
      t("toasts.policySaved"),
    );

  const startAddonCheckout = () =>
    run("checkout", async () => {
      const res = await api<{ url: string }>("/v1/billing/browser-addon", {
        method: "POST",
        body: { currency: cur, returnSlug: slug },
      });
      window.location.href = res.url;
    });

  const cancelAddon = () =>
    run(
      "addon-cancel",
      async () => {
        await api("/v1/billing/browser-addon", { method: "DELETE" });
      },
      t("toasts.addonCancelScheduled"),
    );

  const resumeAddon = () =>
    run(
      "addon-resume",
      async () => {
        await api("/v1/billing/browser-addon/resume", { method: "POST" });
      },
      t("toasts.addonResumed"),
    );

  const running = profile?.status === "running";
  const usagePct =
    ent.monthlyMinutes > 0 ? Math.min(100, Math.round((ent.usedMinutes / ent.monthlyMinutes) * 100)) : null;
  const usageTone = usagePct !== null && usagePct >= 95 ? "bad" : usagePct !== null && usagePct >= 80 ? "accent" : "ink";

  return (
    <div className="mt-5 grid gap-5">
      {checkoutState === "success" && (
        <Notice icon="check">{t("checkout.success")}</Notice>
      )}
      {checkoutState === "cancel" && (
        <Notice icon="warn" tone="warn">{t("checkout.cancel")}</Notice>
      )}
      {!ent.workerConfigured && (
        <Notice icon="warn" tone="warn">{t("workerUnavailable")}</Notice>
      )}

      {/* Plan / add-on gate */}
      {!ent.available ? (
        <Panel lift="blue">
          <PanelHead
            title={
              <span className="inline-flex items-center gap-2">
                <Pix name="globe" />
                {t("title")}
              </span>
            }
            action={
              ent.addonAvailable ? (
                <Chip tone="blue">{t("addon.priceChip", { price: fmt(ent.addonPriceCents) })}</Chip>
              ) : (
                <Chip>{t("gate.upgradeChip")}</Chip>
              )
            }
          />
          <div className="grid gap-3.5 px-3.5 py-4 text-[13.5px] leading-[1.55] text-text">
            <p className="m-0">{t("gate.intro")}</p>
            <ul className="m-0 grid gap-1.5 pl-4 text-[13px] text-dim">
              <li>{t("gate.bulletLogin")}</li>
              <li>{t("gate.bulletSleep")}</li>
              <li>{t("gate.bulletSecurity")}</li>
            </ul>
            <div className="flex flex-wrap items-center gap-2.5 pt-1">
              {ent.addonAvailable ? (
                isOwner ? (
                  <Button
                    variant="accent"
                    arrow
                    disabled={busy !== null}
                    onClick={startAddonCheckout}
                  >
                    {busy === "checkout"
                      ? t("addon.redirecting")
                      : t("addon.cta", { price: fmt(ent.addonPriceCents) })}
                  </Button>
                ) : (
                  <span className="text-[13px] text-dim">{t("addon.ownerOnly")}</span>
                )
              ) : (
                <LinkButton href="/billing" variant="ink" arrow>
                  {t("gate.upgradeCta")}
                </LinkButton>
              )}
              {ent.addonAvailable && (
                <Link href="/billing" className="px-link text-[13px]">
                  {t("gate.compareTeam")}
                </Link>
              )}
            </div>
          </div>
          <PanelNote icon="lock">
            {ent.addonAvailable
              ? t("addon.allowanceNote", {
                  hours: fmtHoursMinutes(ent.monthlyMinutes),
                  concurrent: ent.maxConcurrent,
                })
              : t("gate.teamNote")}
          </PanelNote>
        </Panel>
      ) : (
        <>
          {/* Session & status panel */}
          <Panel lift="blue">
            <PanelHead
              title={
                <span className="inline-flex items-center gap-2">
                  <Pix name="globe" />
                  {t("title")}
                </span>
              }
              action={
                !settings.enabled ? (
                  <Chip>
                    <Lamp tone="off" />
                    {t("status.disabled")}
                  </Chip>
                ) : running && profile?.humanActive ? (
                  <Chip tone="blue" live>
                    {t("status.human")}
                  </Chip>
                ) : running ? (
                  <Chip tone="good" live>
                    {t("status.running")}
                  </Chip>
                ) : (
                  <Chip>
                    <Lamp tone="off" />
                    {t("status.sleeping")}
                  </Chip>
                )
              }
            />

            <PanelRow first roomy>
              <div className="min-w-0 flex-1">
                <div className="text-[13.5px] font-semibold text-ink">{t("enable.label")}</div>
                <div className="mt-0.5 text-[13px] leading-[1.45] text-dim">
                  {settings.enabled ? t("enable.onHint") : t("enable.offHint")}
                </div>
              </div>
              {canManage ? (
                <Button
                  variant={settings.enabled ? "outline" : "ink"}
                  size="sm"
                  disabled={busy !== null || (!settings.enabled && !ent.workerConfigured)}
                  onClick={toggleEnabled}
                >
                  {busy === "toggle"
                    ? t("actions.saving")
                    : settings.enabled
                      ? t("enable.turnOff")
                      : t("enable.turnOn")}
                </Button>
              ) : (
                <span className="text-[12.5px] text-dim">{t("enable.adminOnly")}</span>
              )}
            </PanelRow>

            {settings.enabled && (
              <>
                <PanelRow roomy>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      variant="accent"
                      arrow
                      disabled={!canOpen || busy !== null}
                      onClick={openBrowser}
                    >
                      {busy === "open" ? t("actions.opening") : t("actions.open")}
                    </Button>
                    {running && (
                      <Button
                        variant="outline"
                        disabled={busy !== null}
                        onClick={hibernate}
                      >
                        <Pix name="moon" scale={1} className="mr-1.5" />
                        {busy === "hibernate" ? t("actions.hibernating") : t("actions.hibernate")}
                      </Button>
                    )}
                    {canReset && profile && (
                      confirmReset ? (
                        <span className="inline-flex items-center gap-1.5">
                          <Button
                            variant="outline"
                            size="sm"
                            className="border-bad text-bad hover:bg-bad hover:text-paper"
                            disabled={busy !== null}
                            onClick={resetSession}
                          >
                            {busy === "reset" ? t("actions.resetting") : t("actions.confirmReset")}
                          </Button>
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={busy !== null}
                            onClick={() => setConfirmReset(false)}
                          >
                            {t("actions.cancel")}
                          </Button>
                        </span>
                      ) : (
                        <Button
                          variant="outline"
                          disabled={busy !== null}
                          onClick={() => setConfirmReset(true)}
                        >
                          {t("actions.reset")}
                        </Button>
                      )
                    )}
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={busy !== null}
                    onClick={() => router.refresh()}
                    title={t("actions.refresh")}
                  >
                    <Pix name="rotate" scale={1} />
                    <span className="ml-1.5">{t("actions.refresh")}</span>
                  </Button>
                </PanelRow>

                {!canOpen && ent.workerConfigured && (
                  <div className="px-rule px-3.5 py-2.5 text-[13px] text-dim">
                    {t("access.viewerAdminsOnlyNote")}
                  </div>
                )}

                {fallbackUrl && (
                  <div className="px-rule px-3.5 py-2.5">
                    <Notice icon="warn" tone="warn">
                      {t("popupBlocked")}{" "}
                      <a
                        href={fallbackUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="px-link font-semibold"
                        onClick={() => setFallbackUrl(null)}
                      >
                        {t("openManually")}
                      </a>
                    </Notice>
                  </div>
                )}

                <PanelRow>
                  <span className="text-[13px] font-medium text-ink">{t("meta.mode")}</span>
                  <span className="text-[13px] text-text">
                    {settings.mode === "shared" ? t("meta.modeShared") : t("meta.modePersonal")}
                  </span>
                </PanelRow>

                <PanelRow>
                  <span className="text-[13px] font-medium text-ink">{t("meta.archive")}</span>
                  <span className="font-mono text-[12.5px] text-text">
                    {profile
                      ? `${fmtBytes(profile.archiveBytes)}${profile.lastActiveAt ? ` · ${ago(profile.lastActiveAt, locale)}` : ""}`
                      : t("meta.noSessionYet")}
                  </span>
                </PanelRow>

                <div className="px-rule px-3.5 py-3">
                  <div className="flex items-baseline justify-between gap-4 text-[13px]">
                    <span className="font-medium text-ink">{t("usage.label")}</span>
                    <span className="font-mono text-[12.5px] tabular-nums text-text">
                      {ent.monthlyMinutes < 0
                        ? t("usage.unlimited", { used: fmtHoursMinutes(ent.usedMinutes) })
                        : t("usage.fraction", {
                            used: fmtHoursMinutes(ent.usedMinutes),
                            limit: fmtHoursMinutes(ent.monthlyMinutes),
                          })}
                    </span>
                  </div>
                  {usagePct !== null && (
                    <Meter
                      pct={usagePct}
                      slots={20}
                      tone={usageTone}
                      live={running}
                      label={t("usage.label")}
                      valueText={`${ent.usedMinutes} / ${ent.monthlyMinutes} min`}
                      className="mt-2"
                    />
                  )}
                  <div className="mt-1.5 text-[12.5px] text-dim">
                    {t("usage.concurrent", { count: ent.maxConcurrent })}
                  </div>
                </div>
              </>
            )}

            {ent.addonActive && isOwner && (
              <PanelRow>
                <div className="min-w-0 text-[13px] text-dim">
                  {ent.addonCancelAt
                    ? t("addon.cancelingOn", { date: date(ent.addonCancelAt) })
                    : ent.addonPeriodEnd
                      ? t("addon.renewsOn", { date: date(ent.addonPeriodEnd), price: fmt(ent.addonPriceCents) })
                      : t("addon.activeLabel", { price: fmt(ent.addonPriceCents) })}
                </div>
                {ent.addonCancelAt ? (
                  <Button variant="outline" size="sm" disabled={busy !== null} onClick={resumeAddon}>
                    {t("addon.resume")}
                  </Button>
                ) : (
                  <Button variant="outline" size="sm" disabled={busy !== null} onClick={cancelAddon}>
                    {t("addon.cancel")}
                  </Button>
                )}
              </PanelRow>
            )}

            <PanelNote icon="lock">{t("sleepNote")}</PanelNote>
          </Panel>

          {/* Isolation & access mode (admins only) */}
          {canManage && (
            <Panel>
              <PanelHead
                title={
                  <span className="inline-flex items-center gap-2">
                    <Pix name="people" />
                    {t("access.title")}
                  </span>
                }
                action={
                  modeDirty && (
                    <Button variant="ink" size="sm" disabled={busy !== null} onClick={saveAccess}>
                      {busy === "access" ? t("actions.saving") : t("actions.save")}
                    </Button>
                  )
                }
              />
              <PanelRow first roomy>
                <div className="min-w-0 flex-1">
                  <div className="text-[13.5px] font-semibold text-ink">{t("access.modeLabel")}</div>
                  <div className="mt-0.5 text-[13px] leading-[1.45] text-dim">
                    {mode === "shared" ? t("access.sharedHint") : t("access.personalHint")}
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Pick on={mode === "personal"} onClick={() => setMode("personal")}>
                    {t("access.personal")}
                  </Pick>
                  <Pick
                    on={mode === "shared"}
                    disabled={!ent.sharedAllowed}
                    title={!ent.sharedAllowed ? t("access.sharedTeamOnly") : undefined}
                    onClick={() => ent.sharedAllowed && setMode("shared")}
                  >
                    {t("access.shared")}
                    {!ent.sharedAllowed && <span className="ml-1.5 text-[10.5px] opacity-70">Team</span>}
                  </Pick>
                </div>
              </PanelRow>

              {mode === "shared" && ent.sharedAllowed && (
                <PanelRow roomy>
                  <div className="min-w-0 flex-1">
                    <div className="text-[13.5px] font-semibold text-ink">{t("access.viewerLabel")}</div>
                    <div className="mt-0.5 text-[13px] leading-[1.45] text-dim">
                      {t("access.viewerHint")}
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Pick on={viewerAccess === "admins"} onClick={() => setViewerAccess("admins")}>
                      {t("access.adminsOnly")}
                    </Pick>
                    <Pick on={viewerAccess === "members"} onClick={() => setViewerAccess("members")}>
                      {t("access.allMembers")}
                    </Pick>
                  </div>
                </PanelRow>
              )}

              {!ent.sharedAllowed && (
                <PanelNote icon="user">{t("access.sharedTeamOnly")}</PanelNote>
              )}
            </Panel>
          )}

          {/* Domain security policy (admins only) */}
          {canManage && (
            <Panel>
              <PanelHead
                title={
                  <span className="inline-flex items-center gap-2">
                    <Pix name="shield" />
                    {t("policy.title")}
                  </span>
                }
                action={
                  policyDirty && (
                    <Button variant="ink" size="sm" disabled={busy !== null} onClick={savePolicy}>
                      {busy === "policy" ? t("actions.saving") : t("actions.save")}
                    </Button>
                  )
                }
              />
              <PanelRow first roomy>
                <div className="min-w-0 flex-1">
                  <div className="text-[13.5px] font-semibold text-ink">{t("policy.modeLabel")}</div>
                  <div className="mt-0.5 text-[13px] leading-[1.45] text-dim">
                    {policyMode === "open"
                      ? t("policy.openHint")
                      : policyMode === "blacklist"
                        ? t("policy.blacklistHint")
                        : t("policy.allowlistHint")}
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Pick on={policyMode === "open"} onClick={() => setPolicyMode("open")}>
                    {t("policy.open")}
                  </Pick>
                  <Pick on={policyMode === "blacklist"} onClick={() => setPolicyMode("blacklist")}>
                    {t("policy.blacklist")}
                  </Pick>
                  <Pick on={policyMode === "allowlist"} onClick={() => setPolicyMode("allowlist")}>
                    {t("policy.allowlist")}
                  </Pick>
                </div>
              </PanelRow>

              {policyMode !== "open" && (
                <div className="px-rule px-3.5 py-3">
                  <Field
                    htmlFor="browser-policy-domains"
                    label={
                      policyMode === "blacklist"
                        ? t("policy.blacklistDomainsLabel")
                        : t("policy.allowlistDomainsLabel")
                    }
                    hint={t("policy.domainsHint", { count: parsedDomains.length })}
                  >
                    <Textarea
                      id="browser-policy-domains"
                      className="font-mono text-[13px]"
                      value={domainsText}
                      onChange={(e) => setDomainsText(e.target.value)}
                      placeholder={t("policy.domainsPlaceholder")}
                      spellCheck={false}
                    />
                  </Field>
                </div>
              )}

              <PanelNote icon="shield">{t("policy.invariantsNote")}</PanelNote>
            </Panel>
          )}

          {/* MCP tools exposed on this gateway */}
          {settings.enabled && (
            <Panel>
              <PanelHead
                title={
                  <span className="inline-flex items-center gap-2">
                    <Pix name="plug" />
                    {t("tools.title")}
                  </span>
                }
                count={BROWSER_MCP_TOOLS.length}
              />
              <div className="px-3.5 py-3">
                <p className="m-0 mb-2.5 text-[13px] leading-[1.45] text-dim">{t("tools.hint")}</p>
                <div className="flex flex-wrap gap-1.5">
                  {BROWSER_MCP_TOOLS.map((name) => (
                    <span
                      key={name}
                      className="inline-flex items-center rounded-[5px] border-[1.5px] border-ink bg-ground px-2 py-0.5 font-mono text-[12px] text-ink"
                    >
                      {name}
                    </span>
                  ))}
                </div>
              </div>
            </Panel>
          )}
        </>
      )}
    </div>
  );
}
