"use client";

import { useLocale, useTranslations } from "next-intl";
import { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Input, Lamp, LinkButton, Panel, PanelHead, Textarea } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { api, type ApiError } from "@/lib/api";
import { API_URL } from "@/lib/config";
import type { EnvSkill, EnvView, Skill } from "@/lib/types";
import { CloseButton, ErrorLine, HEADS, PANEL_IN, Pager, ROW_IN, SearchField, Stars, Switch, useFresh } from "./gateway-bits";
import { Notice } from "./notice";
import { ToolIcon } from "./tool-icon";

const DESCRIPTION_MAX = 200;
const BODY_MAX = 32 * 1024;

type Draft = { name: string; slug: string; description: string; body: string };
const emptyDraft: Draft = { name: "", slug: "", description: "", body: "" };
type Sel = { kind: "catalog"; entry: Skill } | { kind: "custom" } | { kind: "edit"; skill: EnvSkill } | null;

function slugOf(name: string): string {
  return name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 64);
}

function fmtStars(n: number): string {
  return n >= 1000 ? `${(n / 1000).toFixed(n >= 10000 ? 0 : 1)}k` : String(n);
}

function repoOf(s: Skill): string | null {
  const m = s.repositoryUrl?.match(/github\.com\/([^/]+\/[^/]+)/);
  return m ? m[1].replace(/\.git$/, "") : null;
}

/** The command that puts the skill on a machine, when there is one. */
function installCommand(s: Skill): string | null {
  const repo = repoOf(s);
  if (s.source === "github" && repo) return `npx skills add ${repo}`;
  return null;
}

function SkillIcon({ s, size = 26 }: { s: Skill; size?: number }) {
  return <ToolIcon mono={s.mono ?? s.name.slice(0, 2).toUpperCase()} icon={null} src={s.logoUrl ?? null} size={size} />;
}

/** Where a skill comes from, as a chip like the "Runs on Exorails" one on tools. */
function SourceBadge({ source }: { source: Skill["source"] }) {
  const t = useTranslations("skills");
  return <Chip tone={source === "exorails" ? "blue" : "ink"}>{source === "github" ? "GitHub" : source === "custom" ? t("yours") : t("byExorails")}</Chip>;
}

/** What the agent sees: the tool card for one skill. */
function AgentPreview({ slug, name, description }: { slug: string; name: string; description: string }) {
  const t = useTranslations("skills");
  return (
    <div className="rounded-lg border-[1.5px] border-ink bg-ground px-3.5 py-3">
      <div className="eyebrow mb-1.5">{t("asAgentSees")}</div>
      <div className="break-all font-mono text-[13px] text-ink">skill__{slug || "…"}</div>
      <div className="mt-0.5 text-[13.5px] font-semibold text-ink">{name || t("untitled")}</div>
      <div className="mt-1 text-[13px] leading-[1.5] text-text">{t("procedure", { description: description || "…" })}</div>
    </div>
  );
}

// The text of a skill as the agent reads it: markdown, not a command.
const BODY = "m-0 overflow-auto whitespace-pre-wrap break-words rounded-lg border-[1.5px] border-ink bg-ground p-3.5 font-mono text-[12.5px] leading-[1.55] text-text";

// The rows of the list follow the width of their panel: the skill and its
// switch over the rest when narrow, one line and its actions when wide.
const COLS = "gap-x-3 gap-y-2 @[480px]:grid-cols-[minmax(0,1fr)_auto] @[880px]:grid-cols-[minmax(0,1.15fr)_minmax(0,1.9fr)_minmax(0,0.95fr)_118px]";
const CELL = {
  main: "@[480px]:col-start-1 @[480px]:row-start-1",
  description: "pl-9 @[480px]:col-start-1 @[480px]:col-end-3 @[880px]:col-start-2 @[880px]:col-end-3 @[880px]:row-start-1 @[880px]:pl-0",
  source: "pl-9 @[480px]:col-start-1 @[480px]:col-end-3 @[880px]:col-start-3 @[880px]:col-end-4 @[880px]:row-start-1 @[880px]:pl-0",
  status: "pl-9 @[480px]:col-start-2 @[480px]:row-start-1 @[480px]:pl-0 @[880px]:col-start-4",
  actions: "pl-9 @[480px]:col-start-1 @[480px]:col-end-3 @[880px]:col-start-2 @[880px]:col-end-5 @[880px]:row-start-2 @[880px]:pl-0",
};

export function SkillsPanel({ view, attached, limit, planName, catalog, mine, community, guides, connectorGuides }: { view: EnvView; attached: EnvSkill[]; limit: number; planName: string; catalog: Skill[]; mine: Skill[]; community: number; guides: Skill[]; connectorGuides: boolean }) {
  const t = useTranslations("skills");
  const locale = useLocale();
  const num = (n: number) => n.toLocaleString(locale === "fr" ? "fr-FR" : "en-US");
  const env = view.environment;
  const router = useRouter();
  const toast = useToast();
  const [open, setOpen] = useState(attached.length === 0);
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<{ q: string; list: Skill[]; total: number; offset: number } | null>(null);
  const [page, setPage] = useState(0);
  const PAGE = 24;
  const [sel, setSel] = useState<Sel>(null);
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const [reading, setReading] = useState<{ id: string; body: string | null } | null>(null);
  const [error, setError] = useState<{ msg: string; field?: string } | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const formRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  // A row drops in only when a refresh brings a skill the list did not have.
  const fresh = useFresh(attached.map((s) => s.id));

  // Search the whole catalogue server-side, debounced, tagged with its query.
  // Every list is a page of the catalogue, with or without a query.
  const trimmed = query.trim();
  useEffect(() => {
    const ctl = new AbortController();
    const timer = setTimeout(async () => {
      try {
        const res = await api<{ skills: Skill[]; total: number; offset: number }>(`/v1/skills?q=${encodeURIComponent(trimmed)}&limit=${PAGE}&offset=${page * PAGE}`, { signal: ctl.signal });
        setResults({ q: trimmed, list: res.skills, total: res.total, offset: res.offset });
      } catch (err) {
        if ((err as Error).name !== "AbortError") setResults({ q: trimmed, list: [], total: 0, offset: 0 });
      }
    }, trimmed ? 220 : 0);
    return () => {
      clearTimeout(timer);
      ctl.abort();
    };
  }, [trimmed, page]);

  // Bring the form into view when a card is picked; it mounts in the same commit.
  useEffect(() => {
    if (!sel) return;
    const frame = requestAnimationFrame(() => {
      const reduce = typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      formRef.current?.scrollIntoView({ behavior: reduce ? "auto" : "smooth", block: "start" });
    });
    return () => cancelAnimationFrame(frame);
  }, [sel]);

  const attachedIds = useMemo(() => new Set(attached.map((s) => s.id)), [attached]);
  const q = trimmed.toLowerCase();
  const remote = results?.q === trimmed ? results : null;
  const searching = remote === null;
  const ownRows = page === 0 ? mine.filter((s) => !q || (s.name + " " + s.description + " " + s.slug).toLowerCase().includes(q)) : [];
  const rows = [...ownRows, ...(remote?.list ?? (page === 0 ? catalog : []))].filter((s, i, arr) => arr.findIndex((x) => x.id === s.id) === i);
  const total = remote?.total ?? community;
  const pages = Math.max(1, Math.ceil(total / PAGE));
  const full = limit >= 0 && attached.length >= limit;
  const refresh = () => router.refresh();
  const fail = (err: unknown) => {
    const e = err as ApiError & { field?: string };
    setError({ msg: e.message || t("wentWrong"), field: e.field });
  };

  // A catalogue card adds in one click, like a server without a key does.
  // A card opens the skill in full — what it does, the text the agent will
  // read — and the button to add it lives there, not on the card.
  const [detail, setDetail] = useState<{ id: string; body: string | null } | null>(null);
  const select = async (s: Skill) => {
    if (sel?.kind === "catalog" && sel.entry.id === s.id) return setSel(null);
    setSel({ kind: "catalog", entry: s });
    setError(null);
    if (s.body) return setDetail({ id: s.id, body: s.body });
    setDetail({ id: s.id, body: null });
    try {
      const res = await api<{ skill: Skill }>(`/v1/skills/${s.id}`);
      setDetail({ id: s.id, body: res.skill.body ?? "" });
    } catch {
      setDetail({ id: s.id, body: t("couldNotLoad") });
    }
  };
  const attach = async (s: Skill) => {
    if (attachedIds.has(s.id)) return toast(t("alreadyIn", { name: s.name }));
    if (full) return toast(t("planAllows", { plan: planName, limit }), "bad");
    setBusy(s.id);
    setError(null);
    try {
      await api(`/v1/environments/${env.slug}/skills`, { method: "POST", body: { skillId: s.id } });
      toast(t("addedToast", { name: s.name, slug: s.slug }), "ok");
      setSel(null);
      refresh();
    } catch (err) {
      fail(err);
      toast((err as ApiError).message, "bad");
    } finally {
      setBusy(null);
    }
  };

  async function create() {
    setBusy("create");
    setError(null);
    try {
      await api(`/v1/environments/${env.slug}/skills`, { method: "POST", body: { slug: draft.slug || slugOf(draft.name), name: draft.name, description: draft.description, body: draft.body } });
      toast(t("createdToast"), "ok");
      setDraft(emptyDraft);
      setSel(null);
      setOpen(false);
      refresh();
    } catch (err) {
      fail(err);
    } finally {
      setBusy(null);
    }
  }

  async function save(id: string) {
    setBusy(id);
    setError(null);
    try {
      await api(`/v1/environments/${env.slug}/skills/${id}`, { method: "PATCH", body: { name: draft.name, description: draft.description, body: draft.body } });
      toast(t("savedToast"), "ok");
      setSel(null);
      setDraft(emptyDraft);
      refresh();
    } catch (err) {
      fail(err);
    } finally {
      setBusy(null);
    }
  }

  const toggle = async (s: EnvSkill) => {
    setBusy(s.id);
    try {
      await api(`/v1/environments/${env.slug}/skills/${s.id}`, { method: "PATCH", body: { enabled: !s.enabled } });
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setBusy(null);
    }
  };
  const remove = async (s: EnvSkill) => {
    if (!confirm(t("removeConfirm", { name: s.name }) + (s.source === "custom" ? " " + t("removeCustomNote") : ""))) return;
    try {
      await api(`/v1/environments/${env.slug}/skills/${s.id}`, { method: "DELETE" });
      toast(t("removedToast"), "ok");
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  const [guidesBusy, setGuidesBusy] = useState(false);
  const setGuides = async (on: boolean) => {
    setGuidesBusy(true);
    try {
      await api(`/v1/environments/${env.slug}`, { method: "PATCH", body: { connectorGuides: on } });
      toast(on ? t("guidesOn") : t("guidesOff"), "ok");
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setGuidesBusy(false);
    }
  };
  const read = async (s: Skill) => {
    if (reading?.id === s.id) return setReading(null);
    if (s.body) return setReading({ id: s.id, body: s.body });
    setReading({ id: s.id, body: null });
    try {
      const res = await api<{ skill: Skill }>(`/v1/skills/${s.id}`);
      setReading({ id: s.id, body: res.skill.body ?? "" });
    } catch {
      setReading({ id: s.id, body: t("couldNotLoad") });
    }
  };

  const catalogTitle = trimmed ? t("results", { n: total }) : attached.length === 0 ? t("addFirst") : t("catalogue");
  const editing = sel?.kind === "edit" ? sel.skill : null;
  const showForm = sel?.kind === "custom" || !!editing;
  const enabledCount = attached.filter((s) => s.enabled).length;
  const copyInstall = (cmd: string) => navigator.clipboard.writeText(cmd).then(() => toast(t("installCopied"), "ok"));
  const toggleCatalogue = () => {
    setOpen(!open);
    setSel(null);
    setError(null);
    // The field mounts with the panel: focus it once it is there.
    if (!open) requestAnimationFrame(() => searchRef.current?.focus());
  };


  return (
    <>
      <div className="mt-5 flex flex-wrap items-center gap-x-4 gap-y-3">
        <p className="m-0 min-w-0 max-w-[82ch] flex-1 basis-[320px] text-[14px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
          {t.rich("intro", { code: (c) => <span className="font-mono text-[13px] text-ink">{c}</span> })}
        </p>
        <div className="flex flex-none flex-wrap items-center gap-2">
          {enabledCount > 0 && (
            <LinkButton href={`${API_URL}/v1/environments/${env.slug}/skills/bundle`} external variant="outline" title={t("downloadTitle")}>
              {t("download")}
            </LinkButton>
          )}
          <Button variant={open ? "outline" : "ink"} aria-expanded={open} onClick={toggleCatalogue}>
            {!open && <Pix name="plus" />}
            {open ? t("closeCatalogue") : t("addSkill")}
          </Button>
        </div>
      </div>

      {open && (
        <Panel size="sm" lift className="mt-4" style={PANEL_IN}>
          <PanelHead title={catalogTitle} className="flex-wrap" action={<CloseButton label={t("closeCatalogue")} onClick={toggleCatalogue} />}>
            {searching && (
              <span role="status" className="text-[12.5px] text-dim">
                {t("searching")}
              </span>
            )}
            {full && <Chip tone="warn">{t("fullOn", { limit, plan: planName })}</Chip>}
          </PanelHead>
          <div className="px-3 pt-3.5">
            <SearchField
              inputRef={searchRef}
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setPage(0);
              }}
              placeholder={community > 0 ? t("searchPlaceholder", { shown: catalog.length, community: num(community) }) : t("searchSimple")}
              aria-label={t("searchSimple")}
            />
          </div>
          <div className="mt-2 max-h-[480px] overflow-y-auto px-3 pb-3 pt-1">
            <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fill, minmax(min(100%, 210px), 1fr))" }}>
              {rows.map((s) => {
                const isAdded = attachedIds.has(s.id);
                const on = sel?.kind === "catalog" && sel.entry.id === s.id;
                const repo = repoOf(s);
                return (
                  <button key={s.id} type="button" onClick={() => select(s)} aria-pressed={on} className={`flex min-w-0 cursor-pointer flex-col rounded-lg border-[1.5px] border-ink bg-paper px-2 pb-2 pt-[7px] text-left ${on ? "shadow-[3px_3px_0_var(--accent)]" : "hover:bg-ground"}`}>
                    <span className="flex h-[26px] items-center justify-between gap-2">
                      <SkillIcon s={s} />
                      {s.verified && s.source !== "exorails" && <Chip>{t("verified")}</Chip>}
                    </span>
                    <span className="mt-1 truncate text-[13px] font-semibold leading-[17px] text-ink">{s.name}</span>
                    {repo && <span className="truncate font-mono text-[12px] leading-4 text-dim">{repo}</span>}
                    <span className="mt-0.5 line-clamp-2 text-[12.5px] leading-[1.4] text-text">{s.description}</span>
                    <span className="mt-auto flex flex-wrap items-center gap-x-2 gap-y-1 pt-1.5 text-[12px] leading-4 text-dim">
                      {isAdded ? (
                        <span className="font-semibold text-accent">{t("added")}</span>
                      ) : busy === s.id ? (
                        <span role="status" className="inline-flex items-center gap-1.5 text-accent">
                          <Lamp tone="busy" live />
                          {t("adding")}
                        </span>
                      ) : (
                        <>
                          {typeof s.stars === "number" && s.stars > 0 && <Stars>{fmtStars(s.stars)}</Stars>}
                          <SourceBadge source={s.source} />
                        </>
                      )}
                    </span>
                  </button>
                );
              })}
              <button
                type="button"
                onClick={() => {
                  setSel({ kind: "custom" });
                  setError(null);
                  setDraft(emptyDraft);
                }}
                aria-pressed={sel?.kind === "custom"}
                className={`col-span-full flex min-h-[62px] cursor-pointer items-center gap-2.5 rounded-lg border-[1.5px] border-dashed border-ink bg-paper px-2.5 py-2 text-left ${sel?.kind === "custom" ? "shadow-[3px_3px_0_var(--accent)]" : "hover:bg-ground"}`}
              >
                <span className="px-plate text-ink">
                  <Pix name="plus" />
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block text-[13.5px] font-semibold leading-[18px] text-ink">{t("writeOwn")}</span>
                  <span className="block text-[12.5px] leading-4 text-text">{t("writeOwnBody")}</span>
                </span>
                <Chip className="max-[420px]:hidden">{t("yours")}</Chip>
              </button>
            </div>
            {rows.length === 0 && !searching && <p className="m-0 mt-3 text-[13px] leading-[1.45] text-dim">{t("noMatch")}</p>}
          </div>
          {error && !showForm && <ErrorLine className="px-3 pb-3">{error.msg}</ErrorLine>}
          {pages > 1 && (
            <Pager
              range={t("pageOf", { from: num(page * PAGE + 1), to: num(Math.min((page + 1) * PAGE, total)), total: num(total) })}
              previous={t("previous")}
              next={t("next")}
              onPrevious={page === 0 ? undefined : () => setPage(page - 1)}
              onNext={page + 1 >= pages ? undefined : () => setPage(page + 1)}
            />
          )}
        </Panel>
      )}

      {sel?.kind === "catalog" && (
        <div ref={formRef} className="mt-4 scroll-mt-4 max-md:scroll-mt-[72px]">
          <Panel size="sm" style={PANEL_IN}>
            <PanelHead title={t("cols.skill")} action={<CloseButton label={t("close")} onClick={() => setSel(null)} />}>
              <span className="min-w-0 flex-1 truncate font-mono text-[12.5px] text-text">skill__{sel.entry.slug}</span>
            </PanelHead>
            <div className="grid gap-x-7 gap-y-5 p-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 340px), 1fr))" }}>
              <div className="min-w-0">
                <div className="flex items-start gap-2.5">
                  <SkillIcon s={sel.entry} size={32} />
                  <div className="min-w-0">
                    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                      <span className="min-w-0 break-words text-[16px] font-semibold leading-[1.3] text-ink">{sel.entry.name}</span>
                      <SourceBadge source={sel.entry.source} />
                      {sel.entry.verified && sel.entry.source !== "exorails" && <Chip>{t("verified")}</Chip>}
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[12px] leading-[1.45] text-dim">
                      {typeof sel.entry.stars === "number" && sel.entry.stars > 0 && <Stars>{num(sel.entry.stars)}</Stars>}
                      {repoOf(sel.entry) && (
                        <a href={sel.entry.repositoryUrl ?? "#"} target="_blank" rel="noreferrer" className="px-link break-all font-medium">
                          {repoOf(sel.entry)}
                          {sel.entry.path ? "/" + sel.entry.path : ""}
                        </a>
                      )}
                    </div>
                  </div>
                </div>
                <p className="m-0 mt-3.5 text-[14px] leading-[1.55] text-text">{sel.entry.description}</p>
                <div className="mt-3.5 flex flex-wrap items-center gap-2">
                  <Button onClick={() => attach(sel.entry)} disabled={busy === sel.entry.id || attachedIds.has(sel.entry.id) || full}>
                    {attachedIds.has(sel.entry.id) ? t("alreadyHere") : busy === sel.entry.id ? t("adding") : t("addTo")}
                  </Button>
                  {installCommand(sel.entry) && (
                    <Button variant="outline" onClick={() => copyInstall(installCommand(sel.entry)!)}>
                      <Pix name="copy" />
                      {t("copyInstall")}
                    </Button>
                  )}
                  <Button variant="outline" onClick={() => setSel(null)}>
                    {t("close")}
                  </Button>
                </div>
                {full && !attachedIds.has(sel.entry.id) && (
                  <Notice icon="warn" tone="warn" className="mt-3">
                    {t("planAllowsUpgrade", { plan: planName, limit })}
                  </Notice>
                )}
                {error && !error.field && <ErrorLine className="mt-3">{error.msg}</ErrorLine>}
                <div className="mt-5">
                  <AgentPreview slug={sel.entry.slug} name={sel.entry.name} description={sel.entry.description} />
                </div>
              </div>
              <div className="min-w-0">
                <div className="eyebrow mb-2">{t("whatAgentReads")}</div>
                <pre className={`${BODY} max-h-[560px]`}>{detail?.id === sel.entry.id ? (detail.body ?? t("loading")) : t("loading")}</pre>
              </div>
            </div>
          </Panel>
        </div>
      )}

      {showForm && (
        <div ref={formRef} className="mt-4 scroll-mt-4 max-md:scroll-mt-[72px]">
          <Panel size="sm" style={PANEL_IN}>
            <PanelHead title={editing ? t("edit", { name: editing.name }) : t("yourOwn")} />
            <div className="grid gap-x-7 gap-y-5 p-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 340px), 1fr))" }}>
              <div className="grid min-w-0 content-start gap-4">
                <Field label={t("name")} htmlFor="skill-name" error={error?.field === "name" ? error.msg : null}>
                  <Input id="skill-name" value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value, slug: editing ? draft.slug : slugOf(e.target.value) })} placeholder={t("namePlaceholder")} autoFocus />
                </Field>
                {!editing && (
                  <Field label={t("slug")} htmlFor="skill-slug" hint={t("slugHint")} error={error?.field === "slug" ? error.msg : null}>
                    <Input id="skill-slug" mono value={draft.slug} onChange={(e) => setDraft({ ...draft, slug: slugOf(e.target.value) })} placeholder="reconcile-invoices" />
                  </Field>
                )}
                <Field label={t("description", { n: draft.description.length, max: DESCRIPTION_MAX })} htmlFor="skill-description" hint={t("descriptionHint")} error={error?.field === "description" ? error.msg : null}>
                  <textarea id="skill-description" className="px-field" rows={2} value={draft.description} onChange={(e) => setDraft({ ...draft, description: e.target.value.slice(0, DESCRIPTION_MAX) })} placeholder={t("descriptionPlaceholder")} />
                </Field>
                <Field label={t("instructions", { kb: (draft.body.length / 1024).toFixed(1), max: BODY_MAX / 1024 })} htmlFor="skill-body" hint={t("instructionsHint")} error={error?.field === "body" ? error.msg : null}>
                  <Textarea id="skill-body" rows={14} className="font-mono text-[12.5px]" value={draft.body} onChange={(e) => setDraft({ ...draft, body: e.target.value.slice(0, BODY_MAX) })} placeholder={t("instructionsPlaceholder")} />
                </Field>
                {error && !error.field && <ErrorLine>{error.msg}</ErrorLine>}
                <div className="flex flex-wrap items-center gap-2.5">
                  {editing ? (
                    <Button onClick={() => save(editing.id)} disabled={busy === editing.id}>
                      {busy === editing.id ? t("saving") : t("save")}
                    </Button>
                  ) : (
                    <Button onClick={create} disabled={busy === "create" || full}>
                      {busy === "create" ? t("adding") : t("addTo")}
                    </Button>
                  )}
                  <Button
                    variant="outline"
                    onClick={() => {
                      setSel(null);
                      setDraft(emptyDraft);
                      setError(null);
                    }}
                  >
                    {t("cancel")}
                  </Button>
                </div>
              </div>
              <div className="min-w-0">
                <AgentPreview slug={draft.slug || slugOf(draft.name)} name={draft.name} description={draft.description} />
                <p className="m-0 mt-3 flex items-start gap-2 text-[12.5px] leading-[1.5] text-dim">
                  <Pix name="lock" scale={1} className="mt-[3px]" />
                  <span className="min-w-0">{t("privateNote")}</span>
                </p>
              </div>
            </div>
          </Panel>
        </div>
      )}

      <Panel size="sm" className="@container mt-[22px]">
        <PanelHead title={t("title")} count={attached.length} />
        {attached.length > 0 ? (
          <>
            <div aria-hidden="true" className={`${HEADS} hidden h-[30px] items-center border-b-[1.5px] border-dashed border-[color:var(--dash)] px-3.5 @[880px]:grid ${COLS}`}>
              <span>{t("cols.skill")}</span>
              <span>{t("cols.description")}</span>
              <span>{t("cols.source")}</span>
              <span>{t("cols.status")}</span>
            </div>
            <ul className="m-0 list-none overflow-hidden p-0">
              {attached.map((s, i) => {
                const cmd = installCommand(s);
                const repo = repoOf(s);
                const isReading = reading?.id === s.id;
                return (
                  <li key={s.id} className={`grid ${COLS} px-3.5 py-2.5 ${i > 0 ? "px-rule" : ""}`} style={fresh.has(s.id) ? ROW_IN : undefined}>
                    <div className={`flex min-w-0 items-start gap-2.5 ${CELL.main}`}>
                      <SkillIcon s={s} />
                      <div className="min-w-0">
                        <div className={`break-words text-[14px] font-semibold leading-5 ${s.enabled ? "text-ink" : "text-dim"}`}>{s.name}</div>
                        <div className="break-all font-mono text-[12px] leading-[1.45] text-dim">skill__{s.slug}</div>
                      </div>
                    </div>
                    <div className={`min-w-0 text-[13px] leading-[1.45] text-text ${CELL.description}`}>
                      <div className="line-clamp-2">{s.description}</div>
                    </div>
                    <div className={`flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-[12px] leading-[1.45] text-dim ${CELL.source}`}>
                      <SourceBadge source={s.source} />
                      {typeof s.stars === "number" && s.stars > 0 && <Stars>{fmtStars(s.stars)}</Stars>}
                      {repo && (
                        <a href={s.repositoryUrl ?? "#"} target="_blank" rel="noreferrer" className="px-link min-w-0 max-w-full truncate font-mono font-medium">
                          {repo}
                        </a>
                      )}
                    </div>
                    <div className={`min-w-0 ${CELL.status}`}>
                      <div className="flex items-center gap-2">
                        <Switch checked={s.enabled} disabled={busy === s.id} onChange={() => toggle(s)} label={t("serveSkill", { name: s.name })} title={s.enabled ? t("pause") : t("resume")} />
                        <span className={`text-[12.5px] font-medium ${s.enabled ? "text-ink" : "text-dim"}`}>{s.enabled ? t("served") : t("paused")}</span>
                      </div>
                      {s.upstreamSha && s.upstreamSha !== s.commitSha && (
                        <div className="mt-1.5">
                          <Chip tone="warn">{t("updateInReview")}</Chip>
                        </div>
                      )}
                    </div>
                    <div className={`flex flex-wrap items-center gap-1.5 ${CELL.actions}`}>
                      <Button variant="outline" size="sm" aria-expanded={isReading} onClick={() => read(s)}>
                        {isReading ? t("hide") : t("read")}
                      </Button>
                      {s.source === "custom" && (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            setSel({ kind: "edit", skill: s });
                            setDraft({ name: s.name, slug: s.slug, description: s.description, body: s.body ?? "" });
                            setError(null);
                          }}
                        >
                          {t("editShort")}
                        </Button>
                      )}
                      {cmd && (
                        <Button variant="outline" size="sm" onClick={() => copyInstall(cmd)}>
                          <Pix name="copy" scale={1} />
                          {t("installLocally")}
                        </Button>
                      )}
                      <Button variant="outline" size="sm" onClick={() => remove(s)}>
                        {t("remove")}
                      </Button>
                    </div>
                    {isReading && <pre className={`${BODY} col-span-full max-h-[420px]`}>{reading?.body ?? t("loading")}</pre>}
                  </li>
                );
              })}
            </ul>
          </>
        ) : (
          <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("empty")}</p>
        )}
      </Panel>

      <Panel size="sm" className="mt-[22px]">
        <PanelHead
          title={t("includedTools")}
          className="flex-wrap"
          action={
            <Switch checked={connectorGuides} disabled={guidesBusy} onChange={setGuides}>
              {t("serveGuides")}
            </Switch>
          }
        />
        <p className="m-0 max-w-[86ch] px-3.5 py-3 text-[13px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
          {t("includedHelp")}
        </p>
        {connectorGuides && guides.length > 0 && (
          <ul className="m-0 grid list-none gap-2 px-3.5 pb-3.5 pt-0" style={{ gridTemplateColumns: "repeat(auto-fill, minmax(min(100%, 210px), 1fr))" }}>
            {guides.map((g) => (
              <li key={g.slug} className="flex min-w-0 flex-col rounded-lg border-[1.5px] border-ink bg-paper px-2 pb-2 pt-[7px]">
                <span className="flex h-[26px] items-center justify-between gap-2">
                  <SkillIcon s={g} />
                  <span className="px-chip px-chip-blue" title={t("includedTitle")}>
                    {t("included")}
                  </span>
                </span>
                <span className="mt-1 truncate text-[13px] font-semibold leading-[17px] text-ink">{g.name}</span>
                <span className="truncate font-mono text-[12px] leading-4 text-dim">skill__{g.slug}</span>
                <span className="mt-0.5 line-clamp-2 text-[12.5px] leading-[1.4] text-text">{g.description}</span>
              </li>
            ))}
          </ul>
        )}
        {connectorGuides && guides.length === 0 && <p className="m-0 px-3.5 pb-3.5 text-[13px] leading-[1.5] text-dim">{t("noGuides")}</p>}
      </Panel>
    </>
  );
}
