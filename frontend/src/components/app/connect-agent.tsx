"use client";

import { useTranslations } from "next-intl";
import Link from "next/link";
import { useState, useSyncExternalStore } from "react";
import { snippet, type ClientId, type ConnectMode } from "@/lib/client-snippets";
import { CopyButton } from "@/components/ui/copy-button";
import { Panel, PanelHead, Pre } from "@/components/ui/primitives";
import type { EnvView } from "@/lib/types";
import { Pick } from "./gateway-bits";
import { Notice } from "./notice";

const noop = () => () => {};
const modeKey = (envId: string) => `exo.connect-mode.${envId}`;

function storedMode(envId: string): ConnectMode | null {
  try {
    const v = localStorage.getItem(modeKey(envId));
    return v === "url" || v === "header" || v === "oauth" ? v : null;
  } catch {
    return null;
  }
}

function rememberMode(envId: string, mode: ConnectMode) {
  try {
    localStorage.setItem(modeKey(envId), mode);
  } catch {
    // private window or storage disabled: the choice just is not remembered
  }
}

// Order matters: the first allowed mode is what a new environment offers.
const MODES: ConnectMode[] = ["oauth", "header", "url"];

const CLIENTS: { id: ClientId; label: string }[] = [
  { id: "claude", label: "Claude Code" },
  { id: "cursor", label: "Cursor / VS Code" },
  { id: "codex", label: "Codex" },
];

/** A client's snippet on the terminal block: the URL stands out, the comments step back. */
function Snippet({ text, url }: { text: string; url: string }) {
  const parts = text.split(url);
  return (
    <>
      {parts.map((p, i) => (
        <span key={i}>
          {p.split("\n").map((line, j, arr) => (
            <span key={j}>
              {line.startsWith("//") || line.startsWith("#") ? <span className="px-term-dim">{line}</span> : line}
              {j < arr.length - 1 ? "\n" : ""}
            </span>
          ))}
          {i < parts.length - 1 && <span className="px-term-prompt">{url}</span>}
        </span>
      ))}
    </>
  );
}

/**
 * "Connect an agent": the three ways to present the token, filtered by the
 * environment's access policy, with the per-client snippets for the chosen
 * one.
 */
export function ConnectAgent({ view, mcpUrl, token }: { view: EnvView; mcpUrl: string; token: string | null }) {
  const t = useTranslations("connectAgent");
  const env = view.environment;
  const policy = env.authPolicy ?? "url";
  const allowed = MODES.filter((m) => (policy === "oauth" ? m === "oauth" : policy === "header" ? m !== "url" : true));
  const stored = useSyncExternalStore(
    noop,
    () => storedMode(env.id),
    () => null,
  );
  const [picked, setPicked] = useState<ConnectMode | null>(null);
  const [client, setClient] = useState<ClientId>("claude");
  const wanted = picked ?? stored ?? allowed[0];
  const mode = allowed.includes(wanted) ? wanted : allowed[0];
  const bare = `${mcpUrl}/e/${env.publicId}`;
  const url = mode === "url" ? `${bare}/${token ?? "k_…"}` : bare;
  const text = snippet(client, env.slug, url, mode, token);
  // Without the token the snippet holds a placeholder: nothing worth copying.
  const complete = mode === "oauth" || !!token;
  const settingsLink = (c: React.ReactNode) => (
    <Link href={`/gateways/${env.slug}/connect#settings`} className="px-link">
      {c}
    </Link>
  );

  return (
    <Panel size="sm">
      <PanelHead
        title={t("title")}
        className="flex-wrap"
        action={
          allowed.length > 1 ? (
            <div role="group" aria-label={t("modesLabel")} className="flex gap-[5px]">
              {allowed.map((m) => (
                <Pick
                  key={m}
                  on={mode === m}
                  onClick={() => {
                    setPicked(m);
                    rememberMode(env.id, m);
                  }}
                >
                  {t(`modes.${m}.label`)}
                </Pick>
              ))}
            </div>
          ) : undefined
        }
      />
      <div className="px-3.5 pb-3.5 pt-3">
        <div role="group" aria-label={t("clientsLabel")} className="px-tabs">
          {CLIENTS.map((c) => (
            <button key={c.id} type="button" aria-pressed={client === c.id} onClick={() => setClient(c.id)} className={`px-tab cursor-pointer bg-transparent text-[13px] ${client === c.id ? "border-b-ink font-semibold text-ink" : ""}`}>
              {c.label}
            </button>
          ))}
        </div>
        <Pre className="mt-3">
          <Snippet text={text} url={url} />
        </Pre>
        {(complete || mode === "header") && (
          <div className="mt-2.5 flex flex-wrap items-center gap-2">
            {complete && <CopyButton size="sm" text={text} label={t("copySnippet")} />}
            {mode === "header" && token && <CopyButton size="sm" text={token} label={t("copyToken")} />}
            {mode === "header" && <CopyButton size="sm" text={bare} label={t("copyUrl")} />}
          </div>
        )}
        {mode === "header" && !token && <p className="m-0 mt-2 text-[12.5px] leading-[1.5] text-dim">{t("tokenOnce")}</p>}
        {mode === "url" ? (
          <Notice icon="warn" tone="warn" className="mt-3">
            <b className="font-semibold">{t("urlIsPassword")}</b> {t("modes.url.blurb")} {t.rich("switchBack", { link: settingsLink })}
          </Notice>
        ) : (
          <p className="m-0 mt-3 max-w-[90ch] text-[12.5px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
            {t(`modes.${mode}.blurb`)}
          </p>
        )}
        {allowed.length < MODES.length && <p className="m-0 mt-2 text-[12.5px] leading-[1.5] text-dim">{t.rich(policy === "oauth" ? "policyOAuth" : "policyHeader", { link: settingsLink })}</p>}
        <p className="m-0 mt-2 max-w-[90ch] text-[12.5px] leading-[1.5] text-dim">{t("note")}</p>
      </div>
    </Panel>
  );
}
