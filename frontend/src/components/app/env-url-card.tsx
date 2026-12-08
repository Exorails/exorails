"use client";

import { useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { useEffect, useState, useSyncExternalStore, type ReactNode } from "react";
import { api, ApiError } from "@/lib/api";
import type { Environment } from "@/lib/types";
import { Pix } from "@/components/ui/pix";
import { Button, Panel, Rail } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { recallToken, rememberToken } from "./token-store";

const noop = () => () => {};

export function EnvUrlCard({
  envId,
  publicId,
  slug,
  mcpUrl,
  urlMasked,
  freshToken,
  policy = "url",
  aside,
  asideLabel,
}: {
  envId: string;
  /** The identifier in the gateway URL. */
  publicId: string;
  slug: string;
  mcpUrl: string;
  urlMasked: string;
  freshToken: string | null;
  /** The environment's access policy: under header/oauth the URL is shown without its token. */
  policy?: Environment["authPolicy"];
  /** What the URL leads to (the overview's "Connect an agent"), drawn at the end of a rail, under its label. */
  aside?: ReactNode;
  asideLabel?: string;
}) {
  const t = useTranslations("envUrl");
  const router = useRouter();
  const toast = useToast();
  const [rotated, setRotated] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const stored = useSyncExternalStore(
    noop,
    () => recallToken(envId),
    () => null,
  );
  useEffect(() => {
    if (freshToken) rememberToken(envId, freshToken);
  }, [envId, freshToken]);
  const token = rotated ?? freshToken ?? stored;
  const bare = `${mcpUrl}/e/${publicId}`;
  const tokenInURL = policy === "url";
  const full = tokenInURL && token ? `${bare}/${token}` : null;
  const shown = tokenInURL ? (full ?? urlMasked) : bare;

  const copyText = async (text: string, done: string) => {
    try {
      await navigator.clipboard.writeText(text);
      toast(done, "ok");
    } catch {
      toast(t("copyFailed"), "bad");
    }
  };
  const copy = async () => {
    if (!tokenInURL) return copyText(bare, t("urlCopied"));
    if (!full) {
      toast(t("fullOnce"));
      return;
    }
    await copyText(full, t("urlCopied"));
  };
  const copyToken = async () => {
    if (!token) {
      toast(t("tokenOnce"));
      return;
    }
    await copyText(token, t("tokenCopied"));
  };
  const rotate = async () => {
    if (!confirm(t("rotateConfirm"))) return;
    setBusy(true);
    try {
      const res = await api<{ url: string; token: string }>(`/v1/environments/${slug}/keys/rotate`, { method: "POST" });
      rememberToken(envId, res.token);
      setRotated(res.token);
      toast(policy === "header" ? t("tokenRotated") : t("urlRotated"), "ok");
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setBusy(false);
    }
  };
  const note = policy === "oauth" ? t("oauthNote") : policy === "header" ? t("headerNote") + (token ? "" : " " + t("shownOnce")) : full ? null : t("hashed");
  return (
    <Panel size="sm" lift>
      <div className={`grid gap-x-4 gap-y-2 px-[18px] py-4 ${aside ? "lg:grid-cols-[minmax(0,3.4fr)_minmax(36px,1fr)_auto]" : ""}`}>
        <div className="eyebrow lg:col-start-1 lg:row-start-1">{t("title")}</div>
        <div className="flex min-h-[44px] min-w-0 flex-wrap items-center justify-end gap-x-2.5 gap-y-1.5 rounded-lg border-[1.5px] border-ink bg-paper py-[5px] pl-3 pr-[5px] lg:col-start-1 lg:row-start-2">
          <Pix name="plug" className="text-ink" />
          <span className="min-w-0 flex-1 basis-[180px] break-all font-mono text-[15px] font-medium leading-[1.35] text-ink max-sm:text-[13px]">{shown}</span>
          <Button onClick={copy} className="flex-none">
            <Pix name="copy" />
            {t("copy")}
          </Button>
        </div>
        {aside && (
          <>
            {/* The other way round: agents call the URL. No packet: nothing is shown travelling. */}
            <Rail size="sm" back className="hidden self-center lg:col-start-2 lg:row-start-2 lg:block" />
            {asideLabel && <div className="eyebrow max-lg:mt-2 lg:col-start-3 lg:row-start-1">{asideLabel}</div>}
            <div className="flex min-w-0 items-center lg:col-start-3 lg:row-start-2">{aside}</div>
          </>
        )}
      </div>
      <div className="px-rule flex flex-wrap items-center gap-x-4 gap-y-2.5 px-[18px] py-3">
        {note && <div className="min-w-0 flex-1 basis-[260px] text-[12.5px] leading-[1.45] text-dim">{note}</div>}
        {policy !== "oauth" && (
          <div className="ml-auto flex flex-none flex-wrap gap-2">
            {policy === "header" && (
              <Button variant="outline" size="sm" onClick={copyToken}>
                {t("copyToken")}
              </Button>
            )}
            <Button variant="outline" size="sm" onClick={rotate} disabled={busy}>
              <Pix name="rotate" scale={1} />
              {busy ? t("rotating") : t("rotate")}
            </Button>
          </div>
        )}
      </div>
    </Panel>
  );
}
