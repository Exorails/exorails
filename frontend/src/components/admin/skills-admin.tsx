"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { PANEL_IN, SearchField, Stars } from "@/components/app/gateway-bits";
import { Button, Chip, Field, Input, Select, Textarea } from "@/components/ui/primitives";
import { Blank, Out, Section, Stat, Stats } from "./bits";
import { useAdmin } from "./shell";
import type { Skill } from "@/lib/types";

export type SkillStats = { exorails: number; github: number; custom: number; verified: number; updates: number; attachments: number };

function sourceLabel(s: string): string {
  return s === "exorails" ? "Exorails" : s === "github" ? "GitHub" : "Custom";
}

export function SkillsAdmin({ skills, adoption, stats, query, source }: { skills: Skill[]; adoption: Record<string, number>; stats: SkillStats | null; query: string; source: string }) {
  const router = useRouter();
  const { call } = useAdmin();
  const [q, setQ] = useState(query);
  const [src, setSrc] = useState(source);
  const [open, setOpen] = useState<Skill | null>(null);
  const [upstream, setUpstream] = useState<string | null>(null);
  const [draft, setDraft] = useState<{ name: string; slug: string; description: string; body: string } | null>(null);

  const go = (nq: string, ns: string) => {
    const p = new URLSearchParams();
    if (nq) p.set("q", nq);
    if (ns) p.set("source", ns);
    router.push(`/admin/skills${p.toString() ? "?" + p : ""}`);
  };

  async function load(s: Skill) {
    const res = await call<{ skill: Skill; upstreamBody: string | null }>(`/v1/admin/skills/${s.id}`, { method: "GET" });
    if (!res) return;
    setOpen(res.skill);
    setUpstream(res.upstreamBody);
  }

  async function patch(id: string, body: Record<string, unknown>) {
    const res = await call(`/v1/admin/skills/${id}`, { method: "PATCH", body });
    if (res) router.refresh();
  }

  async function act(id: string, action: "apply" | "refresh") {
    const res = await call<{ skill: Skill; changed?: boolean }>(`/v1/admin/skills/${id}/${action}`, { method: "POST" });
    if (res) {
      if (open?.id === id) await load(res.skill);
      router.refresh();
    }
  }

  async function create() {
    if (!draft) return;
    const res = await call(`/v1/admin/skills`, { method: "POST", body: draft });
    if (res) {
      setDraft(null);
      router.refresh();
    }
  }

  return (
    <div className="grid gap-4">
      {stats && (
        <Stats min={140} className="min-w-0">
          <Stat label="Exorails" value={stats.exorails} />
          <Stat label="GitHub" value={stats.github} sub={`${stats.verified} verified`} />
          <Stat label="Custom" value={stats.custom} sub="private to orgs" />
          <Stat label="Updates pending" value={stats.updates} tone={stats.updates > 0 ? "warn" : undefined} />
          <Stat label="Attachments" value={stats.attachments} />
        </Stats>
      )}

      <Section
        title="All skills"
        count={skills.length}
        lift="blue"
        action={
          <Button size="sm" variant={draft ? "outline" : "ink"} aria-expanded={!!draft} onClick={() => setDraft(draft ? null : { name: "", slug: "", description: "", body: "" })}>
            {draft ? "Cancel" : "New Exorails skill"}
          </Button>
        }
      >
        <form
          role="search"
          className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-2.5"
          onSubmit={(e) => {
            e.preventDefault();
            go(q, src);
          }}
        >
          <SearchField value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search name, slug, repository" aria-label="Search name, slug, repository" className="min-w-0 max-w-[360px] flex-1 basis-[220px]" />
          <Select aria-label="Source" value={src} onChange={(e) => setSrc(e.target.value)} className="!w-auto">
            <option value="">All sources</option>
            <option value="exorails">Exorails</option>
            <option value="github">GitHub</option>
            <option value="verified">Verified only</option>
            <option value="updates">Updates pending</option>
            <option value="inactive">Inactive</option>
          </Select>
          <Button type="submit" variant="outline" className="min-h-[34px]">
            Filter
          </Button>
          <span className="font-mono text-[12px] text-dim">{skills.length} shown</span>
        </form>

        {draft && (
          <div className="border-t-[1.5px] border-ink" style={PANEL_IN}>
            <div className="grid gap-3.5 px-3.5 py-3.5">
              <div className="grid gap-x-3 gap-y-3.5 sm:grid-cols-2">
                <Field label="Name" htmlFor="skill-name">
                  <Input id="skill-name" value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
                </Field>
                <Field label="Slug" htmlFor="skill-slug" hint="Tool name is skill__<slug>.">
                  <Input id="skill-slug" mono value={draft.slug} onChange={(e) => setDraft({ ...draft, slug: e.target.value })} />
                </Field>
              </div>
              <Field label={`Description · ${draft.description.length}/200`} htmlFor="skill-description">
                <Textarea id="skill-description" className="!min-h-16" rows={2} value={draft.description} onChange={(e) => setDraft({ ...draft, description: e.target.value })} />
              </Field>
              <Field label="Body (markdown)" htmlFor="skill-body">
                <Textarea id="skill-body" rows={14} className="font-mono text-[12.5px]" value={draft.body} onChange={(e) => setDraft({ ...draft, body: e.target.value })} />
              </Field>
            </div>
            <div className="flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5">
              <Button onClick={create}>Create</Button>
            </div>
          </div>
        )}

        <ul className={`rows m-0 list-none border-b-0 p-0 ${draft ? "border-t-[1.5px] border-solid border-ink" : "px-rule"}`}>
          {skills.map((s) => {
            const update = !!s.upstreamSha && s.upstreamSha !== s.commitSha;
            const shown = open?.id === s.id;
            return (
              <li key={s.id} className="px-3.5 py-2.5">
                <div className="flex flex-wrap items-start gap-x-4 gap-y-2">
                  <div className="min-w-0 flex-1 basis-[280px]">
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                      <button
                        type="button"
                        aria-expanded={shown}
                        onClick={() => (shown ? setOpen(null) : load(s))}
                        className="min-w-0 cursor-pointer border-0 bg-transparent p-0 text-left text-[14px] font-semibold text-ink underline-offset-[3px] [overflow-wrap:anywhere] hover:text-accent hover:underline"
                      >
                        {s.name}
                      </button>
                      <Chip tone={s.source === "exorails" ? "blue" : "ink"}>{sourceLabel(s.source)}</Chip>
                      {s.verified && <Chip tone="good">verified</Chip>}
                      {!s.active && <Chip tone="warn">inactive</Chip>}
                      {update && <Chip tone="warn">update</Chip>}
                      <span className="font-mono text-[12px] text-dim">skill__{s.slug}</span>
                      {typeof s.stars === "number" && <Stars>{s.stars.toLocaleString("en-US")}</Stars>}
                      <span className="font-mono text-[12px] text-dim">{adoption[s.id] ?? 0} env</span>
                    </div>
                    <div className="mt-1 text-[13px] leading-[1.5] text-text">{s.description}</div>
                    {s.repositoryUrl && (
                      <Out href={s.repositoryUrl} className="mt-1 inline-block break-all font-mono text-[12px] font-normal">
                        {s.repositoryUrl.replace("https://github.com/", "")}
                        {s.path ? "/" + s.path : ""}
                      </Out>
                    )}
                  </div>
                  <div className="flex flex-none flex-wrap items-center justify-end gap-1.5">
                    <Button variant="outline" size="sm" onClick={() => patch(s.id, { verified: !s.verified })}>
                      {s.verified ? "Unverify" : "Verify"}
                    </Button>
                    <Button variant="outline" size="sm" onClick={() => patch(s.id, { active: !s.active })}>
                      {s.active ? "Deactivate" : "Activate"}
                    </Button>
                    {s.source === "github" && (
                      <Button variant="outline" size="sm" onClick={() => act(s.id, "refresh")}>
                        Check origin
                      </Button>
                    )}
                    {update && (
                      <Button size="sm" onClick={() => act(s.id, "apply")}>
                        Apply update
                      </Button>
                    )}
                  </div>
                </div>
                {shown && open && (
                  <div className="mt-3 grid gap-3" style={{ ...PANEL_IN, gridTemplateColumns: upstream ? "repeat(auto-fit, minmax(min(100%, 320px), 1fr))" : "minmax(0,1fr)" }}>
                    <div className="min-w-0">
                      <div className="eyebrow mb-1.5">Served{open.commitSha ? ` · ${open.commitSha.slice(0, 7)}` : ""}</div>
                      <pre className="m-0 max-h-[480px] overflow-auto whitespace-pre-wrap rounded-lg border-[1.5px] border-ink bg-ground p-3.5 font-mono text-[12px] leading-[1.55] text-text [overflow-wrap:anywhere]">{open.body}</pre>
                    </div>
                    {upstream && (
                      <div className="min-w-0">
                        <div className="eyebrow mb-1.5 !text-accent">Upstream{open.upstreamSha ? ` · ${open.upstreamSha.slice(0, 7)}` : ""}</div>
                        <pre className="m-0 max-h-[480px] overflow-auto whitespace-pre-wrap rounded-lg border-[1.5px] border-accent bg-paper p-3.5 font-mono text-[12px] leading-[1.55] text-text [overflow-wrap:anywhere]">{upstream}</pre>
                      </div>
                    )}
                  </div>
                )}
              </li>
            );
          })}
        </ul>
        {skills.length === 0 && <Blank>Nothing matches.</Blank>}
      </Section>
    </div>
  );
}
