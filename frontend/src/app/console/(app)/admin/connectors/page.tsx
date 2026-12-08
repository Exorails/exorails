import Link from "next/link";
import { Blank, Cell, Grid, HeadNote, LEAD, PageHead, PickLink, Picks, Row, RowLink, Section, Stat, Stats, State, Toolbar } from "@/components/admin/bits";
import { Chip, ago } from "@/components/ui/primitives";
import { short } from "@/lib/format";
import { adminGet } from "@/lib/admin-api";
import type { Machine } from "@/lib/types";

type TypeStat = {
  connector: string;
  instances: number;
  orgs: number;
  ok: number;
  needsAuth: number;
  unreachable: number;
  calls24h: number;
  errors24h: number;
  avgMs: number;
  p95Ms: number;
};
type Instance = {
  id: string;
  orgId: string;
  orgName: string;
  envId: string;
  envSlug: string;
  connector: string;
  alias: string;
  status: string;
  statusReason: string;
  lastProbeAt: string | null;
  calls24h: number;
  errors24h: number;
};

function pct(n: number, d: number): string {
  if (!d) return "0%";
  return `${Math.round((n / d) * 100)}%`;
}

export default async function AdminConnectors({ searchParams }: { searchParams: Promise<{ connector?: string; status?: string }> }) {
  const sp = await searchParams;
  const qs = new URLSearchParams();
  if (sp.connector) qs.set("connector", sp.connector);
  if (sp.status) qs.set("status", sp.status);
  const [data, machinesData] = await Promise.all([
    adminGet<{ stats: TypeStat[]; instances: Instance[]; available: { type: string; name: string }[] }>(`/v1/admin/connectors${qs.toString() ? "?" + qs : ""}`),
    adminGet<{ machines: Machine[] }>("/v1/admin/machines").catch(() => null),
  ]);
  const stats = data?.stats ?? [];
  const instances = data?.instances ?? [];
  const machines = machinesData?.machines ?? [];
  const mcols = "minmax(0,1.2fr) minmax(0,1.3fr) minmax(0,1.1fr) 92px minmax(0,1.5fr) minmax(0,.7fr)";
  const totals = stats.reduce(
    (a, s) => ({ instances: a.instances + s.instances, calls: a.calls + s.calls24h, errors: a.errors + s.errors24h, unreachable: a.unreachable + s.unreachable, needsAuth: a.needsAuth + s.needsAuth }),
    { instances: 0, calls: 0, errors: 0, unreachable: 0, needsAuth: 0 },
  );
  const cols = "minmax(0,1.5fr) minmax(0,.9fr) minmax(0,1.3fr) minmax(0,1fr) minmax(0,1.1fr)";
  const icols = "minmax(0,1.5fr) minmax(0,1.1fr) 132px minmax(0,1.4fr) minmax(0,.7fr) minmax(0,.7fr)";
  return (
    <>
      <PageHead
        title="Connectors"
        note="Systems the gateway runs itself (PostgreSQL, MySQL, Redis, MongoDB, SSH, object storage, REST APIs). Health and usage per type across all organizations, and the instances with a problem. All from the call log and probes — no separate log store."
      />
      <Stats>
        <Stat label="Instances" value={totals.instances.toLocaleString("en-US")} sub={`${stats.length} type${stats.length === 1 ? "" : "s"} in use`} />
        <Stat label="Calls, 24h" value={totals.calls.toLocaleString("en-US")} sub={`${pct(totals.errors, totals.calls)} errors`} />
        <Stat label="Unreachable" value={totals.unreachable} tone={totals.unreachable > 0 ? "bad" : undefined} sub="instances down" />
        <Stat label="Need auth" value={totals.needsAuth} tone={totals.needsAuth > 0 ? "warn" : undefined} sub="bad or missing credential" />
      </Stats>

      <Section title="By connector" count={stats.length} className="mt-4">
        <Grid cols={cols} header={["Connector", "Instances", "Health", "Calls 24h", "Latency"]} minWidth={820} label="Connectors by type">
          {stats.map((s) => {
            const name = data?.available.find((a) => a.type === s.connector)?.name ?? s.connector;
            return (
              <Row key={s.connector} cols={cols}>
                <Cell clip className="flex items-baseline gap-2">
                  <RowLink href={`/admin/connectors?connector=${s.connector}`} className={LEAD}>
                    {name}
                  </RowLink>
                  <span className="truncate font-mono text-[12px] text-dim">{s.connector}</span>
                </Cell>
                <Cell clip className="tabular-nums">
                  {s.instances} <span className="text-dim">· {s.orgs} orgs</span>
                </Cell>
                <Cell className="flex flex-wrap gap-1">
                  <Chip tone="good">{s.ok} ok</Chip>
                  {s.needsAuth > 0 && <Chip tone="warn">{s.needsAuth} auth</Chip>}
                  {s.unreachable > 0 && <Chip tone="bad">{s.unreachable} down</Chip>}
                </Cell>
                <Cell clip className="tabular-nums">
                  {s.calls24h.toLocaleString("en-US")}
                  <span className={s.errors24h ? "font-medium text-bad" : "text-dim"}> · {pct(s.errors24h, s.calls24h)} err</span>
                </Cell>
                <Cell mono clip className="text-dim">
                  {Math.round(s.avgMs)}ms avg · {s.p95Ms}ms p95
                </Cell>
              </Row>
            );
          })}
        </Grid>
        {stats.length === 0 && <Blank>No connectors in use yet.</Blank>}
      </Section>

      <Section title="Instances" count={instances.length} className="mt-4">
        <Toolbar>
          <Picks label="Filter the instances">
            <PickLink href={sp.connector ? `/admin/connectors?connector=${sp.connector}` : "/admin/connectors"} on={sp.status !== "issues"}>
              all
            </PickLink>
            <PickLink href="/admin/connectors?status=issues" on={sp.status === "issues"}>
              Only with issues
            </PickLink>
          </Picks>
          {sp.connector && (
            <span className="flex items-center gap-2 font-mono text-[12.5px] text-dim">
              {sp.connector}
              <Link href="/admin/connectors" className="px-link font-sans text-[12.5px]">
                clear
              </Link>
            </span>
          )}
        </Toolbar>
        <Grid cols={icols} header={["Org / env", "Connector", "Status", "Reason", "Calls 24h", "Last probe"]} minWidth={900} label="Connector instances" ruled>
          {instances.map((i) => (
            <Row key={i.id} cols={icols}>
              <Cell clip className="flex items-baseline gap-2">
                <RowLink href={`/admin/orgs/${i.orgId}`} className={LEAD}>
                  {i.orgName}
                </RowLink>
                <span className="truncate font-mono text-[12px] text-dim">
                  {i.envSlug} · {short(i.envId)}
                </span>
              </Cell>
              <Cell clip className="flex items-baseline gap-2">
                <span className={`font-mono text-[12.5px] ${LEAD}`}>{i.connector}</span>
                <span className="truncate font-mono text-[12px] text-dim">{i.alias}</span>
              </Cell>
              <Cell>
                <State value={i.status} />
              </Cell>
              <Cell mono clip className="text-dim" title={i.statusReason}>
                {i.statusReason || "—"}
              </Cell>
              <Cell clip className="tabular-nums">
                {i.calls24h}
                {i.errors24h > 0 && <span className="font-medium text-bad"> · {i.errors24h} err</span>}
              </Cell>
              <Cell clip className="text-dim">
                {ago(i.lastProbeAt)}
              </Cell>
            </Row>
          ))}
        </Grid>
        {instances.length === 0 && <Blank>{sp.status === "issues" ? "No connector has an issue right now." : "No connector instances."}</Blank>}
      </Section>

      <Section
        title="Machines · Exorails Connect"
        head={
          <HeadNote>
            {machines.filter((m) => m.online).length} online / {machines.length}
          </HeadNote>
        }
        className="mt-4"
      >
        <Grid cols={mcols} header={["Machine", "Organization", "Agent", "State", "Routes", "Last seen"]} minWidth={900} label="Machines">
          {machines.map((m) => {
            const routes = m.routes.map((r) => `${r.name} → ${r.host}:${r.port}`);
            return (
              <Row key={m.id} cols={mcols}>
                <Cell clip className="flex items-baseline gap-2">
                  <span className={`font-semibold ${LEAD}`}>{m.name}</span>
                  <span className="truncate font-mono text-[12px] text-dim">{short(m.id)}</span>
                </Cell>
                <Cell clip className="flex items-baseline gap-2">
                  {m.orgId ? (
                    <RowLink href={`/admin/orgs/${m.orgId}`} look="quiet" className={LEAD}>
                      {m.orgName || short(m.orgId)}
                    </RowLink>
                  ) : (
                    <span className="text-dim">—</span>
                  )}
                  {m.envs && m.envs.length > 0 && <span className="truncate font-mono text-[12px] text-dim">{m.envs.map((e) => e.slug).join(", ")}</span>}
                </Cell>
                <Cell mono clip className="text-dim">
                  {m.os}/{m.arch} · v{m.version || "?"}
                </Cell>
                <Cell>
                  <State value={m.status === "disabled" ? "disabled" : m.online ? "online" : "offline"} live={m.status !== "disabled" && m.online} />
                </Cell>
                <Cell mono clip className="text-dim" title={routes.join("\n")}>
                  {routes.length === 0 ? "—" : routes.join(" · ")}
                </Cell>
                <Cell clip className="text-dim">
                  {ago(m.lastSeenAt)}
                </Cell>
              </Row>
            );
          })}
        </Grid>
        {machines.length === 0 && <Blank>No machine enrolled yet.</Blank>}
      </Section>
    </>
  );
}
