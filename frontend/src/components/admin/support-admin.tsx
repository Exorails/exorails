"use client";

import { useState } from "react";
import type { Announcement, Flag, Lead } from "@/app/console/(app)/admin/support/page";
import { Blank, DANGER, Line, Lines, Section } from "./bits";
import { useAdmin } from "./shell";
import { PANEL_IN, Switch } from "@/components/app/gateway-bits";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Input, Select, fmtDate } from "@/components/ui/primitives";

const LEAD_ROW = "grid items-start gap-x-4 gap-y-2 px-3.5 py-2.5 text-[13px] leading-[1.45] md:grid-cols-[minmax(0,1.3fr)_minmax(0,2fr)_150px]";
const FORM = "px-rule grid items-end gap-x-3 gap-y-3.5 px-3.5 py-3.5";

export function SupportAdmin({ announcements, flags, leads, spam }: { announcements: Announcement[]; flags: Flag[]; leads: Lead[]; spam: Lead[] }) {
  const { call } = useAdmin();
  const [showSpam, setShowSpam] = useState(false);
  const [ann, setAnn] = useState({ text: "", kind: "banner", endsAt: "" });
  const [flag, setFlag] = useState({ key: "", enabled: true, rolloutPct: 100, description: "", orgIds: "" });
  const [tpl, setTpl] = useState("verify");
  const [preview, setPreview] = useState<{ subject: string; html: string } | null>(null);
  return (
    <div className="grid gap-4">
      <Section title="Leads (Enterprise)" count={leads.length}>
        {leads.length === 0 && <Blank>No leads yet.</Blank>}
        <ul className="rows m-0 list-none border-b-0 p-0">
          {leads.map((l) => (
            <li key={l.id} className={LEAD_ROW}>
              <div className="min-w-0">
                <div className="font-semibold text-ink [overflow-wrap:anywhere]">
                  {l.name} <span className="font-normal text-dim">· {l.company}</span>
                </div>
                <div className="font-mono text-[12px] text-dim [overflow-wrap:anywhere]">
                  {l.email} · {l.volume} · {fmtDate(l.createdAt)}
                </div>
              </div>
              <div className="min-w-0 text-text">
                {Object.entries(l.needs ?? {})
                  .filter(([, v]) => v)
                  .map(([k]) => k)
                  .join(", ")}
                {l.message && <div className="mt-1 whitespace-pre-wrap text-[12.5px] text-dim [overflow-wrap:anywhere]">{l.message}</div>}
              </div>
              <Select aria-label={`Status of the lead ${l.name}`} value={l.status} onChange={(e) => call(`/v1/admin/leads/${l.id}`, { method: "PATCH", body: { status: e.target.value } }, "Lead updated")}>
                {["new", "contacted", "qualified", "won", "lost", "spam"].map((s) => (
                  <option key={s}>{s}</option>
                ))}
              </Select>
            </li>
          ))}
        </ul>
        {spam.length > 0 && (
          <>
            <div className="flex min-h-8 items-center border-t-[1.5px] border-ink bg-ground px-3.5 py-2">
              <Button variant="outline" size="sm" aria-expanded={showSpam} onClick={() => setShowSpam(!showSpam)}>
                {showSpam ? "Hide" : "Show"} {spam.length} filed as spam
              </Button>
            </div>
            {showSpam && (
              <ul className="rows m-0 list-none border-b-0 border-t-[1.5px] border-solid border-ink p-0" style={PANEL_IN}>
                {spam.map((l) => (
                  <li key={l.id} className={LEAD_ROW}>
                    <div className="min-w-0">
                      <div className="font-semibold text-dim [overflow-wrap:anywhere]">
                        {l.name} <span className="font-normal">· {l.company}</span>
                      </div>
                      <div className="font-mono text-[12px] text-dim [overflow-wrap:anywhere]">
                        {l.email} · {fmtDate(l.createdAt)}
                      </div>
                    </div>
                    <div className="min-w-0 text-dim">
                      <div className="font-mono text-[12px]">
                        scored {l.spamScore}
                        {l.spamReasons && ` · ${l.spamReasons}`}
                      </div>
                      {l.message && <div className="mt-1 line-clamp-3 whitespace-pre-wrap text-[12.5px] [overflow-wrap:anywhere]">{l.message}</div>}
                    </div>
                    <Button variant="outline" className="justify-self-start md:justify-self-stretch" onClick={() => call(`/v1/admin/leads/${l.id}`, { method: "PATCH", body: { status: "new" } }, "Back in the list")}>
                      Not spam
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </Section>

      <Section title="Announcements (banner in the dashboard)" count={announcements.length}>
        {announcements.length === 0 && <Blank>No announcement.</Blank>}
        <Lines>
          {announcements.map((a) => (
            <Line
              key={a.id}
              title={a.text}
              right={a.endsAt ? `until ${fmtDate(a.endsAt)}` : "no end"}
              actions={
                <Button variant="outline" size="sm" className={DANGER} onClick={() => call(`/v1/admin/announcements/${a.id}`, { method: "DELETE" }, "Announcement removed")}>
                  Remove
                </Button>
              }
            >
              <Chip className="mr-2 align-middle">{a.kind}</Chip>
              {a.text}
            </Line>
          ))}
        </Lines>
        <form
          className={FORM}
          style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 160px), 1fr))" }}
          onSubmit={async (e) => {
            e.preventDefault();
            if (await call("/v1/admin/announcements", { method: "POST", body: { text: ann.text, kind: ann.kind, endsAt: ann.endsAt || undefined } }, "Announcement published")) setAnn({ text: "", kind: "banner", endsAt: "" });
          }}
        >
          <Field label="Text" htmlFor="ann-text" className="sm:col-span-2">
            <Input id="ann-text" value={ann.text} onChange={(e) => setAnn({ ...ann, text: e.target.value })} placeholder="Maintenance tonight 22:00–22:30 UTC" />
          </Field>
          <Field label="Kind" htmlFor="ann-kind">
            <Select id="ann-kind" value={ann.kind} onChange={(e) => setAnn({ ...ann, kind: e.target.value })}>
              <option value="banner">banner</option>
              <option value="maintenance">maintenance</option>
            </Select>
          </Field>
          <Field label="Ends (ISO date)" htmlFor="ann-ends">
            <Input id="ann-ends" mono value={ann.endsAt} onChange={(e) => setAnn({ ...ann, endsAt: e.target.value })} placeholder="2026-09-10" />
          </Field>
          <Button type="submit" variant="outline" className="min-h-[34px]" disabled={!ann.text.trim()}>
            Publish
          </Button>
        </form>
      </Section>

      <Section title="Feature flags" count={flags.length}>
        {flags.length === 0 && <Blank>No flag.</Blank>}
        <Lines>
          {flags.map((f) => (
            <Line
              key={f.key}
              title={f.description || undefined}
              actions={
                <>
                  <Chip tone={f.enabled ? "good" : "ink"}>{f.enabled ? `on · ${f.rolloutPct}%` : "off"}</Chip>
                  <Switch checked={f.enabled} label={`Flag ${f.key}`} title={f.enabled ? "Turn off" : "Turn on"} onChange={(on) => call(`/v1/admin/flags/${f.key}`, { method: "PUT", body: { ...f, enabled: on } }, "Flag updated")} />
                  <Button variant="outline" size="sm" className={DANGER} onClick={() => call(`/v1/admin/flags/${f.key}`, { method: "DELETE" }, "Flag deleted")}>
                    Delete
                  </Button>
                </>
              }
            >
              <span className="font-mono text-[12.5px]">{f.key}</span>
              {f.description && <span className="text-dim"> — {f.description}</span>}
            </Line>
          ))}
        </Lines>
        <form
          className={FORM}
          style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 160px), 1fr))" }}
          onSubmit={async (e) => {
            e.preventDefault();
            const orgIds = flag.orgIds.split(",").map((s) => s.trim()).filter(Boolean);
            if (await call(`/v1/admin/flags/${flag.key}`, { method: "PUT", body: { enabled: flag.enabled, rolloutPct: flag.rolloutPct, description: flag.description, orgIds } }, "Flag saved")) setFlag({ key: "", enabled: true, rolloutPct: 100, description: "", orgIds: "" });
          }}
        >
          <Field label="Key" htmlFor="flag-key">
            <Input id="flag-key" mono value={flag.key} onChange={(e) => setFlag({ ...flag, key: e.target.value })} placeholder="inbound_oauth" />
          </Field>
          <Field label="Rollout %" htmlFor="flag-rollout">
            <Input id="flag-rollout" mono type="number" min={0} max={100} value={flag.rolloutPct} onChange={(e) => setFlag({ ...flag, rolloutPct: Number(e.target.value) })} />
          </Field>
          <Field label="Org ids (comma)" htmlFor="flag-orgs">
            <Input id="flag-orgs" mono value={flag.orgIds} onChange={(e) => setFlag({ ...flag, orgIds: e.target.value })} />
          </Field>
          <Field label="Description" htmlFor="flag-description">
            <Input id="flag-description" value={flag.description} onChange={(e) => setFlag({ ...flag, description: e.target.value })} />
          </Field>
          <Button type="submit" variant="outline" className="min-h-[34px]" disabled={!flag.key.trim()}>
            Save flag
          </Button>
        </form>
      </Section>

      <Section title="Email templates">
        <div className="flex flex-wrap items-end gap-2.5 px-3.5 py-3.5">
          <Field label="Template" htmlFor="email-template" className="min-w-[200px]">
            <Select id="email-template" value={tpl} onChange={(e) => setTpl(e.target.value)}>
              {["verify", "magic", "reset", "invite", "free_exhausted", "spend_cap", "grant_expired", "connection_expired", "payment_failed", "suspended"].map((t) => (
                <option key={t}>{t}</option>
              ))}
            </Select>
          </Field>
          <Button
            variant="outline"
            className="min-h-[34px]"
            onClick={async () => {
              const res = await call<{ subject: string; html: string }>("/v1/admin/emails/preview", { method: "POST", body: { template: tpl } });
              if (res) setPreview(res);
            }}
          >
            Preview
          </Button>
          <Button variant="outline" className="min-h-[34px]" onClick={() => call("/v1/admin/emails/preview?send=1", { method: "POST", body: { template: tpl } }, "Test email sent to you")}>
            Send me a test
          </Button>
        </div>
        {preview && (
          <div className="border-t-[1.5px] border-ink" style={PANEL_IN}>
            <div className="border-b-[1.5px] border-ink bg-ground px-3.5 py-2 font-mono text-[12.5px] text-text [overflow-wrap:anywhere]">
              <span className="text-dim">Subject:</span> {preview.subject}
            </div>
            <iframe title="Email preview" srcDoc={preview.html} className="block h-[420px] w-full border-0 bg-paper" sandbox="" />
          </div>
        )}
      </Section>
      <p className="m-0 flex items-center gap-2 text-[13px] text-dim">
        <Pix name="log" scale={1} />
        Every action on this page is written to the admin audit log.
      </p>
    </div>
  );
}
