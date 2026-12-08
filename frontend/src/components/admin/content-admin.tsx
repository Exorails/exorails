"use client";

import { useState } from "react";
import type { Entry, Incident } from "@/app/console/(app)/admin/content/page";
import { Blank, DANGER, Line, Lines, Section, State } from "./bits";
import { useAdmin } from "./shell";
import { PANEL_IN } from "@/components/app/gateway-bits";
import { Button, Chip, Field, Input, Select, Textarea, ago, fmtDate } from "@/components/ui/primitives";

const emptyEntry: Entry = { id: "", slug: "", title: "", bodyMd: "", tags: [], publishedAt: null, createdAt: "" };

const FOOT = "flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5";

export function ContentAdmin({ entries, incidents }: { entries: Entry[]; incidents: Incident[] }) {
  const { call } = useAdmin();
  const [entry, setEntry] = useState<Entry | null>(null);
  const [inc, setInc] = useState<{ id: string; title: string; status: string; components: string; update: string } | null>(null);
  return (
    <div className="grid gap-4">
      <Section
        title="Changelog"
        count={entries.length}
        action={
          <Button size="sm" onClick={() => setEntry({ ...emptyEntry })}>
            New entry
          </Button>
        }
      >
        {entry && (
          <form
            className="border-b-[1.5px] border-ink"
            style={PANEL_IN}
            onSubmit={async (e) => {
              e.preventDefault();
              const isNew = !entry.id;
              const res = await call(isNew ? "/v1/admin/changelog" : `/v1/admin/changelog/${entry.id}`, { method: isNew ? "POST" : "PATCH", body: entry }, "Changelog saved");
              if (res) setEntry(null);
            }}
          >
            <div className="grid gap-3.5 px-3.5 py-3.5">
              <div className="grid items-end gap-x-3 gap-y-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 220px), 1fr))" }}>
                <Field label="Title" htmlFor="changelog-title">
                  <Input id="changelog-title" value={entry.title} onChange={(e) => setEntry({ ...entry, title: e.target.value })} />
                </Field>
                <Field label="Tags (comma)" htmlFor="changelog-tags">
                  <Input id="changelog-tags" mono value={entry.tags.join(", ")} onChange={(e) => setEntry({ ...entry, tags: e.target.value.split(",").map((s) => s.trim()).filter(Boolean) })} placeholder="gateway, security" />
                </Field>
                <Field label="Published at (ISO, empty = draft)" htmlFor="changelog-published">
                  <Input id="changelog-published" mono value={entry.publishedAt ?? ""} onChange={(e) => setEntry({ ...entry, publishedAt: e.target.value || null })} placeholder="2026-09-10T09:00:00Z" />
                </Field>
              </div>
              <Field label="Body (paragraphs separated by blank lines)" htmlFor="changelog-body">
                <Textarea id="changelog-body" value={entry.bodyMd} onChange={(e) => setEntry({ ...entry, bodyMd: e.target.value })} className="!min-h-40" />
              </Field>
            </div>
            <div className={FOOT}>
              <Button type="submit">Save</Button>
              <Button variant="outline" onClick={() => setEntry({ ...entry, publishedAt: new Date().toISOString() })}>
                Set published now
              </Button>
              <Button variant="outline" onClick={() => setEntry(null)}>
                Cancel
              </Button>
            </div>
          </form>
        )}
        {entries.length === 0 && <Blank>No entries yet.</Blank>}
        <Lines>
          {entries.map((e) => (
            <Line
              key={e.id}
              right={e.tags.join(", ")}
              actions={
                <>
                  {e.publishedAt ? <Chip tone="good">published {fmtDate(e.publishedAt)}</Chip> : <Chip>draft</Chip>}
                  <Button variant="outline" size="sm" onClick={() => setEntry({ ...e })}>
                    Edit
                  </Button>
                  <Button variant="outline" size="sm" className={DANGER} onClick={() => confirm("Delete this entry?") && call(`/v1/admin/changelog/${e.id}`, { method: "DELETE" }, "Entry deleted")}>
                    Delete
                  </Button>
                </>
              }
            >
              <span className="font-semibold">{e.title}</span>
            </Line>
          ))}
        </Lines>
      </Section>

      <Section
        title="Incidents (status page)"
        count={incidents.length}
        action={
          <Button size="sm" onClick={() => setInc({ id: "", title: "", status: "investigating", components: "gateway", update: "" })}>
            Open incident
          </Button>
        }
      >
        {inc && (
          <form
            className="border-b-[1.5px] border-ink"
            style={PANEL_IN}
            onSubmit={async (e) => {
              e.preventDefault();
              const body = { title: inc.title, status: inc.status, components: inc.components.split(",").map((s) => s.trim()).filter(Boolean), update: inc.update };
              const res = await call(inc.id ? `/v1/admin/incidents/${inc.id}` : "/v1/admin/incidents", { method: inc.id ? "PATCH" : "POST", body }, "Incident saved");
              if (res) setInc(null);
            }}
          >
            <div className="grid gap-3.5 px-3.5 py-3.5">
              <div className="grid items-end gap-x-3 gap-y-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 220px), 1fr))" }}>
                <Field label="Title" htmlFor="incident-title">
                  <Input id="incident-title" value={inc.title} onChange={(e) => setInc({ ...inc, title: e.target.value })} />
                </Field>
                <Field label="Status" htmlFor="incident-status">
                  <Select id="incident-status" value={inc.status} onChange={(e) => setInc({ ...inc, status: e.target.value })}>
                    {["investigating", "identified", "monitoring", "resolved"].map((s) => (
                      <option key={s}>{s}</option>
                    ))}
                  </Select>
                </Field>
                <Field label="Components (comma)" htmlFor="incident-components">
                  <Input id="incident-components" mono value={inc.components} onChange={(e) => setInc({ ...inc, components: e.target.value })} placeholder="gateway, api" />
                </Field>
              </div>
              <Field label="Update text (posted to the timeline)" htmlFor="incident-update">
                <Textarea id="incident-update" value={inc.update} onChange={(e) => setInc({ ...inc, update: e.target.value })} />
              </Field>
            </div>
            <div className={FOOT}>
              <Button type="submit">Save</Button>
              <Button variant="outline" onClick={() => setInc(null)}>
                Cancel
              </Button>
            </div>
          </form>
        )}
        {incidents.length === 0 && <Blank>No incidents.</Blank>}
        <Lines>
          {incidents.map((i) => (
            <Line
              key={i.id}
              right={`${i.components.join(", ")} · ${ago(i.startedAt)}`}
              actions={
                <>
                  <State value={i.status} live={!i.resolvedAt} />
                  <Button variant="outline" size="sm" onClick={() => setInc({ id: i.id, title: i.title, status: i.status, components: i.components.join(", "), update: "" })}>
                    Update
                  </Button>
                </>
              }
            >
              <span className="font-semibold">{i.title}</span>
            </Line>
          ))}
        </Lines>
      </Section>
    </div>
  );
}
