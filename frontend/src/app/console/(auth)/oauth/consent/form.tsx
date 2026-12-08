"use client";

import { useTranslations } from "next-intl";
import { useState } from "react";
import { api, ApiError } from "@/lib/api";
import { AuthBody } from "@/components/app/auth-forms";
import { ErrorLine } from "@/components/app/gateway-bits";
import { Button, Field, Select } from "@/components/ui/primitives";

type Info = { client: { id: string; name: string; kind: string; redirectHost: string }; environments: { id: string; name: string; slug: string; orgId: string; orgName: string }[] };

const TITLE = "headline m-0 text-[24px] font-bold leading-[1.15] tracking-[-0.03em]";

/** An agent asks for its own access to a gateway: the person picks the gateway, then authorizes or denies. */
export function ConsentForm({ params, info }: { params: Record<string, string | undefined>; info: Info | null }) {
  const t = useTranslations("auth.consent");
  const [envId, setEnvId] = useState(info?.environments[0]?.id ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const body = { clientId: params.client_id, redirectUri: params.redirect_uri, codeChallenge: params.code_challenge, state: params.state, resource: params.resource, scope: params.scope, envId };
  if (!info) {
    return (
      <AuthBody title={t("eyebrow")} icon="shield">
        <h2 className={TITLE}>{t("cannot")}</h2>
        <p className="m-0 mt-3 text-[15px] leading-[1.55] text-text">{t("unknown")}</p>
      </AuthBody>
    );
  }
  const decide = async (approve: boolean) => {
    setBusy(true);
    setError(null);
    try {
      const res = await api<{ redirect: string }>(approve ? "/v1/oauth/approve" : "/v1/oauth/deny", { method: "POST", body });
      window.location.assign(res.redirect);
    } catch (err) {
      setError((err as ApiError).message);
      setBusy(false);
    }
  };
  return (
    <AuthBody title={t("eyebrow")} icon="shield">
      <h2 className={TITLE}>{t.rich("let", { name: info.client.name, client: (c) => <span className="break-words text-accent">{c}</span> })}</h2>
      <p className="m-0 mt-3 text-[14.5px] leading-[1.55] text-text">{t.rich("explain", { host: info.client.redirectHost || t("callback"), h: (c) => <span className="break-all font-mono text-[12.5px] text-ink">{c}</span> })}</p>
      {info.environments.length === 0 ? (
        <p className="m-0 mt-4 rounded-lg border-[1.5px] border-dashed border-dim px-3 py-2.5 text-[14px] leading-[1.5] text-text">{t.rich("none", { slug: params.slug ?? "", s: (c) => <span className="break-all font-mono text-[13px] text-ink">{c}</span> })}</p>
      ) : (
        <Field label={t("assistant")} htmlFor="consent-gateway" className="mt-4">
          <Select id="consent-gateway" value={envId} onChange={(e) => setEnvId(e.target.value)} className="min-h-10 text-[15px]">
            {info.environments.map((e) => (
              <option key={e.id} value={e.id}>
                {e.name} · {e.orgName}
              </option>
            ))}
          </Select>
        </Field>
      )}
      {error && <ErrorLine className="mt-4">{error}</ErrorLine>}
      <div className="mt-5 flex flex-wrap items-center gap-2.5">
        <Button disabled={busy || !envId} arrow={!busy} className="min-h-10 flex-1 text-[14.5px]" onClick={() => decide(true)}>
          {busy ? "…" : t("authorize")}
        </Button>
        <Button variant="outline" disabled={busy} className="min-h-10 text-[14.5px]" onClick={() => decide(false)}>
          {t("deny")}
        </Button>
      </div>
      <p className="px-rule m-0 mt-6 pt-4 font-mono text-[12px] leading-[1.5] text-dim">{t("footer", { kind: info.client.kind === "cimd" ? t("cimd") : t("dcr") })}</p>
    </AuthBody>
  );
}
