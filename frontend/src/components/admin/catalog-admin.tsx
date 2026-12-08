"use client";

import { usePathname, useRouter } from "next/navigation";
import { useState } from "react";
import type { CatalogEntry } from "@/lib/types";
import { Blank, Cell, DANGER, Grid, LEAD, Row, Section, Stat, Stats, State, Toolbar } from "./bits";
import { useAdmin } from "./shell";
import { Check, PANEL_IN, SearchField, Stars } from "@/components/app/gateway-bits";
import { ToolIcon } from "@/components/app/tool-icon";
import { Pix } from "@/components/ui/pix";
import { fmtStars } from "@/lib/format";
import { Button, Chip, Field, Input, Select, ago } from "@/components/ui/primitives";

export type CatalogStats = {
  curated: number;
  registry: number;
  registryActive: number;
  verified: number;
  logos: number;
  logoTried: number;
  probed: number;
  probeOk: number;
  probeAuth: number;
  probeFailed: number;
  oauth: number;
  lastSync: string | null;
};

const empty: CatalogEntry = { id: "", name: "", description: "", url: "", transport: "http", authMode: "none", secretName: "", secretHint: "", icon: "", mono: "", docsUrl: "", verified: false, active: true, sort: 100, headerName: "" };

function probeText(c: CatalogEntry): string {
  if (!c.probedAt) return "not probed";
  switch (c.probeStatus) {
    case "ok":
      return `ok · ${c.probeTools ?? 0} tools`;
    case "auth":
      return "answers · needs credential";
    default:
      return `${c.probeStatus ?? "?"}`;
  }
}

export function CatalogAdmin({ entries, adoption, stats, query, source }: { entries: CatalogEntry[]; adoption: Record<string, number>; stats: CatalogStats | null; query: string; source: string }) {
  const { call, toast } = useAdmin();
  const router = useRouter();
  const path = usePathname();
  const [edit, setEdit] = useState<CatalogEntry | null>(null);
  const [q, setQ] = useState(query);
  const [src, setSrc] = useState(source);
  const cols = "28px minmax(0,1.6fr) minmax(0,1.2fr) minmax(0,1fr) 64px minmax(0,1.2fr) 246px";
  const e = edit;
  const go = (nq: string, ns: string) => {
    const p = new URLSearchParams();
    if (nq.trim()) p.set("q", nq.trim());
    if (ns) p.set("source", ns);
    router.push(p.toString() ? `${path}?${p}` : path);
  };
  const run = (job: string, label: string) => call(`/v1/admin/system/jobs/${job}/run`, { method: "POST" }, `${label} queued — check System → jobs`);

  return (
    <div className="grid gap-4">
      {stats && (
        <Stats className="min-w-0">
          <Stat label="Curated" value={stats.curated} sub={`${stats.verified} verified`} />
          <Stat label="MCP Registry" value={stats.registryActive.toLocaleString("en-US")} sub={stats.lastSync ? `synced ${ago(stats.lastSync)}` : "never synced"} />
          <Stat label="Probed" value={stats.probed.toLocaleString("en-US")} sub={`${stats.probeOk.toLocaleString("en-US")} ok · ${stats.probeAuth.toLocaleString("en-US")} need auth · ${stats.probeFailed.toLocaleString("en-US")} down`} />
          <Stat label="Logos" value={stats.logos.toLocaleString("en-US")} sub={`${stats.logoTried.toLocaleString("en-US")} tried`} />
          <Stat label="OAuth" value={stats.oauth.toLocaleString("en-US")} sub="entries" />
        </Stats>
      )}

      <Section title="Registry jobs">
        <Toolbar>
          <Button variant="outline" size="sm" onClick={() => run("registry_sync", "Registry sync")}>
            Sync registry now
          </Button>
          <Button variant="outline" size="sm" onClick={() => run("registry_probe", "Probe batch")}>
            Probe a batch
          </Button>
          <Button variant="outline" size="sm" onClick={() => run("registry_logos", "Logo batch")}>
            Fetch logos
          </Button>
          <span className="min-w-0 flex-1 basis-[280px] text-[12.5px] leading-[1.45] text-dim">Sync runs daily at 03:00 UTC; probes and logos every 10 minutes (500 and 400 entries per run). Queued runs execute one after another.</span>
        </Toolbar>
      </Section>

      <Section
        title="Entries"
        count={entries.length}
        lift="blue"
        action={
          <Button size="sm" onClick={() => setEdit({ ...empty })}>
            New entry
          </Button>
        }
      >
        <form
          role="search"
          className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-2.5"
          onSubmit={(ev) => {
            ev.preventDefault();
            go(q, src);
          }}
        >
          <SearchField value={q} onChange={(x) => setQ(x.target.value)} placeholder="Search name, registry name, URL, id" aria-label="Search name, registry name, URL, id" className="min-w-0 max-w-[380px] flex-1 basis-[240px]" />
          <Select aria-label="Source" value={src} onChange={(x) => setSrc(x.target.value)} className="!w-auto">
            <option value="">Curated (default)</option>
            <option value="verified">Verified only</option>
            <option value="manual">Manual entries</option>
            <option value="registry">Registry entries</option>
          </Select>
          <Button type="submit" variant="outline" className="min-h-[34px]">
            Filter
          </Button>
          {(query || source) && (
            <Button variant="link" onClick={() => go("", "")}>
              Reset
            </Button>
          )}
          <span className="text-[12.5px] text-dim">
            {entries.length} shown{query || source ? "" : " · search to reach the registry import"}
          </span>
        </form>

        {e && (
          <form
            className="border-t-[1.5px] border-ink"
            style={PANEL_IN}
            onSubmit={async (ev) => {
              ev.preventDefault();
              const exists = e.id && entries.some((x) => x.id === e.id);
              const res = await call(exists ? `/v1/admin/catalog/${e.id}` : "/v1/admin/catalog", { method: exists ? "PATCH" : "POST", body: e }, "Catalog saved");
              if (res) setEdit(null);
            }}
          >
            <div className="grid items-start gap-x-3 gap-y-3.5 px-3.5 py-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 220px), 1fr))" }}>
              <Field label="Id (slug)" htmlFor="cat-id">
                <Input id="cat-id" mono value={e.id} onChange={(x) => setEdit({ ...e, id: x.target.value })} placeholder="github" disabled={e.source === "registry"} />
              </Field>
              <Field label="Name" htmlFor="cat-name">
                <Input id="cat-name" value={e.name} onChange={(x) => setEdit({ ...e, name: x.target.value })} />
              </Field>
              <Field label="Description" htmlFor="cat-description" className="col-span-full">
                <Input id="cat-description" value={e.description} onChange={(x) => setEdit({ ...e, description: x.target.value })} />
              </Field>
              <Field label="URL (empty = user's own server)" htmlFor="cat-url" className="sm:col-span-2">
                <Input id="cat-url" mono value={e.url} onChange={(x) => setEdit({ ...e, url: x.target.value })} />
              </Field>
              <Field label="Transport" htmlFor="cat-transport">
                <Select id="cat-transport" value={e.transport} onChange={(x) => setEdit({ ...e, transport: x.target.value })}>
                  <option value="http">http</option>
                  <option value="sse">sse</option>
                </Select>
              </Field>
              <Field label="Auth" htmlFor="cat-auth" hint="Saving locks the auth mode: probes stop changing it.">
                <Select id="cat-auth" value={e.authMode} onChange={(x) => setEdit({ ...e, authMode: x.target.value })}>
                  {["none", "token", "header", "oauth", "url"].map((a) => (
                    <option key={a}>{a}</option>
                  ))}
                </Select>
              </Field>
              <Field label="Header name (auth = header)" htmlFor="cat-header">
                <Input id="cat-header" mono value={e.headerName ?? ""} onChange={(x) => setEdit({ ...e, headerName: x.target.value })} placeholder="X-API-Key" />
              </Field>
              <Field label="Secret name" htmlFor="cat-secret-name">
                <Input id="cat-secret-name" mono value={e.secretName ?? ""} onChange={(x) => setEdit({ ...e, secretName: x.target.value })} />
              </Field>
              <Field label="Secret hint" htmlFor="cat-secret-hint">
                <Input id="cat-secret-hint" value={e.secretHint ?? ""} onChange={(x) => setEdit({ ...e, secretHint: x.target.value })} />
              </Field>
              <Field label="Icon (simpleicons slug)" htmlFor="cat-icon">
                <Input id="cat-icon" mono value={e.icon ?? ""} onChange={(x) => setEdit({ ...e, icon: x.target.value })} />
              </Field>
              <Field label="Mono (2 letters)" htmlFor="cat-mono">
                <Input id="cat-mono" mono value={e.mono} onChange={(x) => setEdit({ ...e, mono: x.target.value.slice(0, 2) })} />
              </Field>
              <Field label="Docs URL" htmlFor="cat-docs">
                <Input id="cat-docs" mono value={e.docsUrl ?? ""} onChange={(x) => setEdit({ ...e, docsUrl: x.target.value })} />
              </Field>
              <Field label="Sort" htmlFor="cat-sort">
                <Input id="cat-sort" mono type="number" value={e.sort} onChange={(x) => setEdit({ ...e, sort: Number(x.target.value) })} />
              </Field>
              <div className="flex flex-wrap items-center gap-x-5 gap-y-2 self-end pb-[7px]">
                <Check checked={e.active} onChange={(x) => setEdit({ ...e, active: x.target.checked })}>
                  active
                </Check>
                <Check checked={e.verified} onChange={(x) => setEdit({ ...e, verified: x.target.checked })}>
                  verified
                </Check>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5">
              <Button type="submit">Save</Button>
              <Button variant="outline" onClick={() => setEdit(null)}>
                Cancel
              </Button>
            </div>
          </form>
        )}

        <div className={e ? "border-t-[1.5px] border-ink" : ""}>
          <Grid cols={cols} header={[{ label: "Logo", hidden: true }, "Entry", "URL", "Auth · probe", { label: "Used by", num: true }, "State", { label: "Actions", hidden: true }]} minWidth={1080} label="Catalog entries" ruled={!e}>
            {entries.map((c) => (
              <Row key={c.id} cols={cols}>
                <Cell>
                  <ToolIcon mono={c.mono} icon={c.icon} logoId={c.hasLogo ? c.id : null} size={26} />
                </Cell>
                <Cell>
                  <div className="flex items-baseline gap-2">
                    <span className={`font-semibold ${LEAD}`}>{c.name}</span>
                    <span className="truncate font-mono text-[12px] text-dim">{c.registryName ?? c.id}</span>
                    {typeof c.stars === "number" && <Stars>{fmtStars(c.stars)}</Stars>}
                  </div>
                  <div className="truncate text-[12px] text-dim" title={c.description}>
                    {c.description}
                  </div>
                </Cell>
                <Cell mono clip className="text-dim" title={c.url}>
                  {c.url || "(user's server)"}
                </Cell>
                <Cell>
                  <div className="flex items-center gap-1.5 font-mono text-[12.5px]">
                    {c.authMode}
                    {c.authLocked && <Pix name="lock" scale={1} label="auth mode locked" className="text-dim" />}
                  </div>
                  {c.source === "registry" && (
                    <div className={`truncate font-mono text-[12px] ${c.probeStatus === "unreachable" || c.probeStatus === "error" ? "font-medium text-bad" : "text-dim"}`} title={c.probeReason ?? undefined}>
                      {probeText(c)}
                    </div>
                  )}
                </Cell>
                <Cell num>
                  {adoption[c.id] ?? 0} <span className="text-dim">envs</span>
                </Cell>
                <Cell>
                  <div className="flex flex-wrap gap-1">
                    <State value={c.active ? "active" : "inactive"} tone={c.active ? "good" : "warn"} />
                    {c.verified && <Chip tone="blue">verified</Chip>}
                  </div>
                  <div className="mt-0.5 truncate font-mono text-[12px] text-dim">{c.source === "registry" ? `registry${c.registryStatus && c.registryStatus !== "active" ? " · " + c.registryStatus : ""}` : "manual"}</div>
                </Cell>
                <Cell className="flex flex-wrap justify-end gap-1.5">
                  <Button variant="outline" size="sm" onClick={() => call(`/v1/admin/catalog/${c.id}/verify`, { method: "POST", body: { verified: !c.verified } }, c.verified ? "Removed from the curated list" : "Marked verified: it now shows in every catalogue")}>
                    {c.verified ? "Unverify" : "Verify"}
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => setEdit({ ...c })}>
                    Edit
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={async () => {
                      const res = await call<{ status: string; reason: string; toolCount: number }>(`/v1/admin/catalog/${c.id}/test`, { method: "POST" });
                      if (res) toast(`${c.name}: ${res.status}${res.reason ? " — " + res.reason : ""}${res.toolCount ? ` · ${res.toolCount} tools` : ""}`);
                    }}
                  >
                    Test
                  </Button>
                  <Button variant="outline" size="sm" className={DANGER} onClick={() => confirm(`Delete ${c.name} from the catalog?`) && call(`/v1/admin/catalog/${c.id}`, { method: "DELETE" }, "Entry deleted")}>
                    Delete
                  </Button>
                </Cell>
              </Row>
            ))}
          </Grid>
        </div>
        {entries.length === 0 && <Blank>Nothing matches.</Blank>}
      </Section>
    </div>
  );
}
