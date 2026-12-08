"use client";

import { useLocale, useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { api, ApiError } from "@/lib/api";
import type { EnvMemberRow, EnvView } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Input, Panel, PanelHead, fmtDate } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { ErrorLine, ROW_IN, Switch, initials, useFresh } from "./gateway-bits";

/**
 * Who may use this gateway: the people listed, or everyone in the company.
 * Each of them gets their own URL (or signs in with OAuth); removing someone
 * revokes theirs at once.
 */
export function AccessPanel({ view, members, me }: { view: EnvView; members: EnvMemberRow[]; me: string }) {
  const t = useTranslations("access");
  const locale = useLocale();
  const env = view.environment;
  const router = useRouter();
  const toast = useToast();
  const [email, setEmail] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // Closing the gateway takes it away from everyone not listed, at once:
  // said next to the switch while it is open, and after it was closed.
  const [closed, setClosed] = useState(false);
  // A row drops in only when a refresh brings someone the list did not have.
  const fresh = useFresh(members.map((m) => m.userId));

  const setOpen = async (openToAll: boolean) => {
    try {
      await api(`/v1/environments/${env.slug}`, { method: "PATCH", body: { openToAll } });
      toast(openToAll ? t("openedAll") : t("openedListed"), "ok");
      setClosed(!openToAll);
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  const roleName = (role: string) => (t.has(`roles.${role}`) ? t(`roles.${role}`) : role);

  return (
    <>
      <p className="m-0 mt-5 max-w-[86ch] text-[14px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
        {t("help")}
      </p>
      <Panel size="sm" lift className="mt-4">
        <PanelHead title={t("shareTitle")} />
        <form
          className="px-3.5 pb-3.5 pt-3"
          onSubmit={async (e) => {
            e.preventDefault();
            setError(null);
            if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.trim())) return setError(t("validEmail"));
            setBusy(true);
            try {
              const res = await api<{ added: boolean; invited?: boolean }>(`/v1/environments/${env.slug}/members`, { method: "POST", body: { email } });
              setEmail("");
              toast(res.added ? t("added") : t("invited"), "ok");
              router.refresh();
            } catch (err) {
              setError((err as ApiError).message);
            } finally {
              setBusy(false);
            }
          }}
        >
          <div className="flex flex-wrap items-end gap-2.5">
            <Field label={t("emailLabel")} htmlFor="access-email" className="min-w-[200px] max-w-[420px] flex-1">
              <Input id="access-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder={t("placeholder")} aria-invalid={error ? true : undefined} />
            </Field>
            <Button type="submit" disabled={busy} className="min-h-[34px]">
              {busy ? "…" : t("share")}
            </Button>
          </div>
          {error && <ErrorLine className="mt-2">{error}</ErrorLine>}
        </form>
        <div className="px-rule flex flex-wrap items-center gap-x-4 gap-y-2 px-3.5 py-3">
          <Switch checked={env.openToAll} onChange={setOpen}>
            {t("everyone")}
          </Switch>
          {(env.openToAll || closed) && <span className="min-w-0 flex-1 basis-[260px] text-[12.5px] leading-[1.45] text-dim">{t("closeNote")}</span>}
        </div>
      </Panel>
      <Panel size="sm" className="mt-[22px]">
        <PanelHead title={t("title")} count={members.length} />
        {members.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="px-table min-w-[560px]">
              <thead>
                <tr>
                  <th>{t("person")}</th>
                  <th>{t("role")}</th>
                  <th>{t("since")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {members.map((m) => (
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
                      <Chip>{roleName(m.orgRole || m.role)}</Chip>
                    </td>
                    <td className="whitespace-nowrap text-[13px] text-text">{m.createdAt ? fmtDate(m.createdAt, locale) : "—"}</td>
                    <td className="text-right">
                      {!env.openToAll && m.userId !== me && (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={async () => {
                            try {
                              await api(`/v1/environments/${env.slug}/members/${m.userId}`, { method: "DELETE" });
                              toast(t("removed", { name: m.name || m.email, gateway: env.name }), "ok");
                              router.refresh();
                            } catch (err) {
                              toast((err as ApiError).message, "bad");
                            }
                          }}
                        >
                          {t("remove")}
                        </Button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("nobody")}</p>
        )}
      </Panel>
      <p className="m-0 mt-4 flex max-w-[86ch] items-start gap-2 text-[12.5px] leading-[1.5] text-dim">
        <Pix name="user" scale={1} className="mt-[5px]" />
        <span className="min-w-0">{t("personalNote")}</span>
      </p>
    </>
  );
}
