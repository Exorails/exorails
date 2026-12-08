"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import type { AccessKey, TeamData } from "@/app/console/(app)/members/page";
import { api, ApiError } from "@/lib/api";
import { CopyButton } from "@/components/ui/copy-button";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Input, Panel, PanelHead, Select, ago, fmtDate } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { ErrorLine, ROW_IN, initials, useFresh } from "./gateway-bits";
import { Notice } from "./notice";

// A select that sits in a table row.
const ROW_SELECT = "px-field min-h-[28px] w-auto py-0.5 text-[13px]";

/**
 * The people of the company: inviting, roles, removal; for the plans that
 * have them, the review of every gateway URL held and enforced single sign-on.
 */
export function TeamPanel({ data, keys, me }: { data: TeamData; keys: AccessKey[]; me: string }) {
  const t = useTranslations("members");
  const locale = useLocale();
  const router = useRouter();
  const toast = useToast();
  const [email, setEmail] = useState("");
  const [role, setRole] = useState("member");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [inviteUrl, setInviteUrl] = useState<string | null>(null);
  const [sso, setSso] = useState({ provider: data.ssoPolicy?.provider ?? "", domain: data.ssoPolicy?.domain ?? "", githubOrg: data.ssoPolicy?.githubOrg ?? "" });
  const canManage = data.role === "owner" || data.role === "admin";
  const isOwner = data.role === "owner";
  const roleName = (r: string) => (r === "owner" ? t("owner") : r === "admin" ? t("admin") : t("member"));
  // A row drops in only when a refresh brings someone the list did not have.
  const fresh = useFresh([...data.members.map((m) => m.userId), ...data.invites.map((inv) => inv.id)]);

  const call = async (fn: () => Promise<unknown>, msg: string) => {
    try {
      await fn();
      toast(msg, "ok");
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };

  return (
    <>
      {data.maxSeats >= 0 && data.members.length + data.invites.length >= data.maxSeats && (
        <Notice icon="people" className="mt-4">
          {t("full", { n: data.maxSeats })}{" "}
          <Link href="/billing" className="px-link whitespace-nowrap">
            {t("seePlans")}
          </Link>
        </Notice>
      )}
      {canManage && (
        <Panel size="sm" lift className="mt-4">
          <PanelHead title={t("inviteBy")} />
          <form
            className="px-3.5 pb-3.5 pt-3"
            onSubmit={async (e) => {
              e.preventDefault();
              setError(null);
              if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.trim())) return setError(t("validEmail"));
              setBusy(true);
              try {
                const res = await api<{ inviteUrl?: string }>("/v1/team/invites", { method: "POST", body: { email, role } });
                setEmail("");
                if (res.inviteUrl) setInviteUrl(res.inviteUrl);
                toast(t("inviteSent"), "ok");
                router.refresh();
              } catch (err) {
                setError((err as ApiError).message);
              } finally {
                setBusy(false);
              }
            }}
          >
            <div className="flex flex-wrap items-end gap-2.5">
              <Field label={t("email")} htmlFor="invite-email" className="min-w-[200px] max-w-[420px] flex-1">
                <Input id="invite-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="colleague@acme.com" aria-invalid={error ? true : undefined} />
              </Field>
              <Field label={t("role")} htmlFor="invite-role" className="w-[168px] max-w-full">
                <Select id="invite-role" value={role} onChange={(e) => setRole(e.target.value)}>
                  <option value="member">{t("member")}</option>
                  <option value="admin">{t("admin")}</option>
                </Select>
              </Field>
              <Button type="submit" disabled={busy} className="min-h-[34px]">
                {t("send")}
              </Button>
            </div>
            {error && <ErrorLine className="mt-2">{error}</ErrorLine>}
            {inviteUrl && (
              <div className="mt-3 flex flex-wrap items-center gap-2 rounded-md border-[1.5px] border-ink bg-ground px-3 py-2">
                <span className="text-[12.5px] font-semibold text-ink">{t("inviteLinkLabel")}</span>
                <code className="min-w-0 flex-1 truncate font-mono text-[12px] text-text" title={inviteUrl}>
                  {inviteUrl}
                </code>
                <CopyButton text={inviteUrl} label={t("copyLink")} copiedLabel={t("copiedLink")} size="sm" />
              </div>
            )}
          </form>
        </Panel>
      )}

      <Panel size="sm" className="mt-[22px]">
        <PanelHead title={t("title")} count={data.members.length} />
        <div className="overflow-x-auto">
          <table className="px-table min-w-[680px]">
            <thead>
              <tr>
                <th>{t("cols.member")}</th>
                <th>{t("cols.role")}</th>
                <th className="num">{t("cols.gateways")}</th>
                <th>{t("cols.since")}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {data.members.map((m) => {
                const editable = canManage && m.role !== "owner" && m.userId !== me;
                const listed = m.environments ?? m.gateways ?? 0;
                return (
                  <tr key={m.userId} style={fresh.has(m.userId) ? ROW_IN : undefined}>
                    <td>
                      <div className="flex items-center gap-2.5">
                        <span aria-hidden="true" className="grid h-[26px] w-[26px] flex-none place-items-center rounded-md bg-ink font-pixel text-[13px] leading-none text-paper">
                          {initials(m.name, m.email)}
                        </span>
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 font-semibold leading-[1.35] text-ink">
                            <span className="min-w-0 break-words">{m.name || m.email}</span>
                            {m.userId === me && <Chip tone="blue">{t("you")}</Chip>}
                          </div>
                          {m.name && <div className="break-all text-[12.5px] leading-[1.35] text-dim">{m.email}</div>}
                        </div>
                      </div>
                    </td>
                    <td>
                      {editable ? (
                        <select aria-label={t("cols.role")} value={m.role} onChange={(e) => call(() => api(`/v1/team/members/${m.userId}`, { method: "PATCH", body: { role: e.target.value } }), t("roleUpdated"))} className={ROW_SELECT}>
                          <option value="member">{t("member")}</option>
                          <option value="admin">{t("admin")}</option>
                          {isOwner && <option value="owner">{t("owner")}</option>}
                        </select>
                      ) : (
                        <Chip>{roleName(m.role)}</Chip>
                      )}
                    </td>
                    <td className="num text-[13px] text-text">{listed > 0 ? listed : <span className="text-dim">{t("none")}</span>}</td>
                    <td className="whitespace-nowrap text-[13px] text-text">{fmtDate(m.since, locale)}</td>
                    <td className="text-right">
                      {editable && (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            if (!confirm(t("removeConfirm", { email: m.email }))) return;
                            void call(() => api(`/v1/team/members/${m.userId}`, { method: "DELETE" }), t("removed"));
                          }}
                        >
                          {t("remove")}
                        </Button>
                      )}
                    </td>
                  </tr>
                );
              })}
              {data.invites.map((inv) => (
                <tr key={inv.id} style={fresh.has(inv.id) ? ROW_IN : undefined}>
                  <td>
                    <div className="flex items-center gap-2.5">
                      <span aria-hidden="true" className="grid h-[26px] w-[26px] flex-none place-items-center rounded-md border-[1.5px] border-dashed border-dim text-dim">
                        <Pix name="user" />
                      </span>
                      <div className="min-w-0">
                        <div className="font-semibold leading-[1.35] text-ink">{t("invited")}</div>
                        <div className="break-all text-[12.5px] leading-[1.35] text-dim">{inv.email}</div>
                      </div>
                    </div>
                  </td>
                  <td>
                    <Chip>{roleName(inv.role)}</Chip>
                  </td>
                  <td className="num text-dim">—</td>
                  <td>
                    <Chip tone="warn">{t("pending")}</Chip>
                  </td>
                  <td className="text-right">
                    {canManage && (
                      <Button variant="outline" size="sm" onClick={() => call(() => api(`/v1/team/invites/${inv.id}`, { method: "DELETE" }), t("inviteCancelled"))}>
                        {t("cancel")}
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Panel>

      {data.accessReview && canManage && (
        <Panel size="sm" className="mt-[22px]">
          <PanelHead title={t("accessReview")} count={keys.length}>
            <span className="ml-auto min-w-0 text-right text-[12.5px] leading-[1.3] text-dim">{t("everyUrl")}</span>
          </PanelHead>
          {keys.length > 0 ? (
            <div className="overflow-x-auto">
              <table className="px-table min-w-[720px]">
                <thead>
                  <tr>
                    <th>{t("gateway")}</th>
                    <th>{t("holder")}</th>
                    <th>URL</th>
                    <th>{t("lastUsed")}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {keys.map((k) => (
                    <tr key={k.id}>
                      <td>
                        <Link href={`/gateways/${k.envSlug}`} className="font-semibold text-ink no-underline hover:text-accent">
                          {k.envName}
                        </Link>
                      </td>
                      <td>
                        <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] text-text">
                          <span className="min-w-0 break-all">{k.userEmail ?? "—"}</span>
                          {k.kind !== "url" && <Chip>{k.kind}</Chip>}
                        </span>
                      </td>
                      <td className="whitespace-nowrap font-mono text-[12.5px] text-ink">{k.tokenPrefix}</td>
                      <td className={`whitespace-nowrap text-[13px] tabular-nums ${k.lastUsedAt ? "text-text" : "text-dim"}`} suppressHydrationWarning>
                        {ago(k.lastUsedAt, locale)}
                      </td>
                      <td className="text-right">
                        <Button variant="outline" size="sm" onClick={() => call(() => api(`/v1/environments/${k.envSlug}/keys/${k.id}`, { method: "DELETE" }), t("urlRevoked"))}>
                          {t("revoke")}
                        </Button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("noUrls")}</p>
          )}
        </Panel>
      )}

      {data.ssoEnabled && isOwner && (
        <Panel size="sm" className="mt-[22px]">
          <PanelHead title={t("ssoTitle")} action={<Pix name="shield" scale={1} className="text-accent" />} />
          <form
            className="px-3.5 pb-3.5 pt-3"
            onSubmit={(e) => {
              e.preventDefault();
              void call(() => api("/v1/team/sso-policy", { method: "PUT", body: sso }), sso.provider ? t("ssoOn") : t("ssoOff"));
            }}
          >
            <p className="m-0 mb-3 max-w-[86ch] text-[13.5px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
              {t("ssoHelp")}
            </p>
            <div className="flex flex-wrap items-end gap-2.5">
              <Field label={t("provider")} htmlFor="sso-provider" className="min-w-[200px] max-w-[280px] flex-1">
                <Select id="sso-provider" value={sso.provider} onChange={(e) => setSso({ ...sso, provider: e.target.value })}>
                  <option value="">{t("notEnforced")}</option>
                  <option value="google">Google Workspace</option>
                  <option value="microsoft">Microsoft Entra ID</option>
                  <option value="github">GitHub</option>
                  <option value="oidc">SSO (OIDC)</option>
                </Select>
              </Field>
              {(sso.provider === "google" || sso.provider === "microsoft" || sso.provider === "oidc") && (
                <Field label={sso.provider === "google" ? t("workspaceDomain") : t("emailDomain")} htmlFor="sso-domain" className="min-w-[200px] max-w-[280px] flex-1">
                  <Input id="sso-domain" mono value={sso.domain} onChange={(e) => setSso({ ...sso, domain: e.target.value })} placeholder="acme.com" />
                </Field>
              )}
              {sso.provider === "github" && (
                <Field label={t("githubOrg")} htmlFor="sso-github" className="min-w-[200px] max-w-[280px] flex-1">
                  <Input id="sso-github" mono value={sso.githubOrg} onChange={(e) => setSso({ ...sso, githubOrg: e.target.value })} placeholder="acme" />
                </Field>
              )}
              <Button type="submit" variant="outline" className="min-h-[34px]">
                {t("save")}
              </Button>
            </div>
          </form>
        </Panel>
      )}
    </>
  );
}
