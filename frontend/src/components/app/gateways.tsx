"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import type { EnvSummary } from "@/app/console/(app)/gateways/page";
import { api, ApiError } from "@/lib/api";
import { APP_URL } from "@/lib/config";
import { Button, Chip, Field, Input, LinkButton, Panel, PanelHead, Rail, ago, fmtNum } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { recallToken, rememberToken } from "./token-store";
import { ToolPlate, type ToolRef } from "./tool-icon";

const slugify = (s: string) =>
  s
    .toLowerCase()
    .normalize("NFD")
    .replace(/[̀-ͯ]/g, "")
    .trim()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 48);

/** The form that creates a gateway: a name, and the identifier it gets in the console and the API. */
export function NewGatewayForm({ canCancel }: { canCancel: boolean }) {
  const t = useTranslations("gateways.newForm");
  const router = useRouter();
  const toast = useToast();
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [error, setError] = useState<{ msg: string; field?: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const appHost = APP_URL.replace(/^https?:\/\//, "");
  return (
    <Panel size="sm" lift="blue" className="mt-4">
      <PanelHead title={t("eyebrow")} />
      <div className="grid gap-x-8 gap-y-6 p-4 sm:p-5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 280px), 1fr))" }}>
        <form
          className="grid content-start gap-4"
          onSubmit={async (e) => {
            e.preventDefault();
            if (!name.trim()) return setError({ msg: t("nameRequired"), field: "name" });
            setBusy(true);
            setError(null);
            try {
              const res = await api<{ environment: { id: string; slug: string }; url: string; token: string }>("/v1/environments", { method: "POST", body: { name: name.trim(), slug: slug.trim() || undefined } });
              rememberToken(res.environment.id, res.token);
              toast(t("created"), "ok");
              router.push(`/gateways/${res.environment.slug}/tools`);
              router.refresh();
            } catch (err) {
              const ae = err as ApiError;
              setError({ msg: ae.message, field: ae.field });
            } finally {
              setBusy(false);
            }
          }}
        >
          <Field label={t("name")} htmlFor="new-gateway-name" error={error?.field === "name" || (error && error.field !== "slug") ? error.msg : null}>
            <Input
              id="new-gateway-name"
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                if (!slugTouched) setSlug(slugify(e.target.value));
              }}
              placeholder={t("namePlaceholder")}
              autoFocus
            />
          </Field>
          <Field label={t("identifier")} htmlFor="new-gateway-slug" hint={t("identifierHint")} error={error?.field === "slug" ? error.msg : null}>
            <div className="px-field flex items-center">
              <span className="whitespace-nowrap font-mono text-[13px] text-dim">
                <span className="max-sm:hidden">{appHost}</span>/gateways/
              </span>
              <input
                id="new-gateway-slug"
                value={slug}
                onChange={(e) => {
                  setSlugTouched(true);
                  setSlug(e.target.value);
                }}
                placeholder="acme-api"
                className="min-w-0 flex-1 p-0 font-mono text-[13px] text-accent"
              />
            </div>
          </Field>
          <div className="mt-1 flex flex-wrap items-center gap-2.5">
            <Button type="submit" disabled={busy} arrow>
              {busy ? t("creating") : t("create")}
            </Button>
            {canCancel && (
              <LinkButton href="/gateways" variant="outline">
                {t("cancel")}
              </LinkButton>
            )}
          </div>
        </form>
        <div className="grid content-start gap-2.5">
          <div className="eyebrow">{t("next")}</div>
          <p className="m-0 text-[14px] leading-[1.55] text-text" style={{ textWrap: "pretty" }}>
            {t("nextBody")}
          </p>
        </div>
      </div>
    </Panel>
  );
}

// The plates a card shows before it counts the rest.
const PLATES = 5;

/**
 * The gateways as cards: name, status and identifier, the tools' logos, how
 * busy it is, who it is shared with, and the viewer's URL with its copy
 * button. `tools` holds each gateway's tools by gateway id, when they could
 * be read.
 */
export function GatewayCards({ envs, tools = {} }: { envs: EnvSummary[]; tools?: Record<string, ToolRef[]> }) {
  const t = useTranslations("gateways.cards");
  const tu = useTranslations("envUrl");
  const locale = useLocale();
  const toast = useToast();
  // The list masks the token of a URL that carries one: the full URL is
  // known only to the browser that saw the gateway created or rotated.
  const copy = async (e: EnvSummary) => {
    const masked = e.urlMasked ?? "";
    const token = masked.endsWith("…") ? recallToken(e.id) : null;
    const url = masked.endsWith("…") ? (token ? masked.slice(0, masked.lastIndexOf("/") + 1) + token : null) : masked;
    if (!url) return toast(tu("fullOnce"));
    try {
      await navigator.clipboard.writeText(url);
      toast(tu("urlCopied"), "ok");
    } catch {
      toast(tu("copyFailed"), "bad");
    }
  };
  return (
    <ul className="m-0 mt-3 grid list-none gap-3 p-0" style={{ gridTemplateColumns: "repeat(auto-fill, minmax(min(100%, 300px), 1fr))" }}>
      {envs.map((e) => {
        const list = tools[e.id];
        return (
          <li key={e.id} className="px-card relative flex flex-col gap-[5px] rounded-[10px] p-3 focus-within:shadow-[4px_4px_0_var(--ink)]">
            {/* The rail marches on a gateway that serves; no packet rides it: the list does not watch calls. */}
            {!e.suspendedAt && <Rail size="sm" className="absolute inset-x-0 top-0.5" />}
            <div className="flex min-h-[22px] items-center gap-[9px]">
              <Link href={`/gateways/${e.slug}`} className="min-w-0 truncate font-display text-[17px] font-bold leading-[22px] tracking-[-0.02em] text-ink no-underline after:absolute after:inset-0">
                {e.name}
              </Link>
              {e.suspendedAt ? (
                <Chip tone="warn">{t("paused")}</Chip>
              ) : (
                <Chip tone="good" live className="pointer-events-none">
                  {t("live")}
                </Chip>
              )}
              <span className="ml-auto min-w-0 flex-[0_1_auto] truncate font-mono text-[12.5px] leading-[22px] text-dim">{e.slug}</span>
            </div>
            <div className="flex min-h-[28px] items-center gap-1">
              {e.toolsCount === 0 ? (
                <span className="text-[13px] text-dim">{t("nothing")}</span>
              ) : list && list.length > 0 ? (
                // The plates let the click through to the card's link.
                <span role="img" aria-label={t("tools", { n: e.toolsCount })} className="pointer-events-none flex min-w-0 items-center gap-1">
                  {list.slice(0, PLATES).map((x) => (
                    <ToolPlate key={x.id} tool={x} />
                  ))}
                  {list.length > PLATES && <span className="px-count ml-0.5">+{list.length - PLATES}</span>}
                </span>
              ) : (
                <span className="text-[13px] text-text">{t("tools", { n: e.toolsCount })}</span>
              )}
              <span className="ml-auto flex flex-none flex-col items-end whitespace-nowrap pl-2">
                <span className="font-pixel text-[12px] font-medium uppercase leading-[13px] tracking-[0.05em] text-dim">{t("lastCall")}</span>
                <span className="text-[13px] font-semibold leading-[15px] tabular-nums text-ink" suppressHydrationWarning>
                  {ago(e.lastCallAt, locale)}
                </span>
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-x-3 text-[13px] leading-[18px] text-text">
              <span>
                <b className="font-semibold text-ink">{fmtNum(e.calls30d, locale)}</b> {t("calls")}
              </span>
              {e.secretsCount > 0 && <span>{t("credentials", { n: e.secretsCount })}</span>}
              <span className="ml-auto">{e.openToAll ? t("wholeCompany") : typeof e.peopleCount === "number" ? t("people", { n: e.peopleCount }) : ""}</span>
            </div>
            {e.urlMasked ? (
              <div className="relative z-[1] mt-auto flex h-[30px] items-center overflow-hidden rounded-lg border-[1.5px] border-ink bg-paper pl-2">
                <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-text">{e.urlMasked.replace(/^https?:\/\//, "")}</span>
                <button type="button" onClick={() => copy(e)} aria-label={t("copyUrl", { name: e.name })} className="flex-none cursor-pointer self-stretch border-l-[1.5px] border-ink bg-ground px-[9px] text-[12.5px] font-semibold text-ink hover:bg-ink hover:text-paper focus-visible:outline-offset-[-2px]">
                  {tu("copy")}
                </button>
              </div>
            ) : (
              <div className="mt-auto flex h-[30px] items-center text-[12.5px] text-dim">{t("noUrl")}</div>
            )}
          </li>
        );
      })}
    </ul>
  );
}
