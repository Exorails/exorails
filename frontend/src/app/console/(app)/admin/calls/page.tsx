import { Blank, CallChip, Cell, Foot, Grid, Line, Lines, PageHead, Row, RowLink, Section } from "@/components/admin/bits";
import { CallsFilter } from "@/components/admin/calls-filter";
import { ago, fmtNum } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";
import { API_URL } from "@/lib/config";
import { short } from "@/lib/format";
import type { Call } from "@/lib/types";

type Agg = {
  topTools: { toolName: string; calls: number; errors: number; avgMs: number }[];
  byStatus: { status: string; calls: number }[];
  topOrgs: { orgId: string; calls: number; errors: number }[];
  hotKeysLastHour: { keyId: string; envId: string; calls: number }[];
};

export default async function AdminCalls({ searchParams }: { searchParams: Promise<Record<string, string | undefined>> }) {
  const sp = await searchParams;
  const qs = new URLSearchParams();
  for (const k of ["org", "env", "tool", "status", "agent", "since", "cursor"]) if (sp[k]) qs.set(k, sp[k]!);
  const [data, agg] = await Promise.all([adminGet<{ calls: Call[]; nextCursor: string }>(`/v1/admin/calls?${qs}`), adminGet<Agg>("/v1/admin/calls/aggregates")]);
  const calls = data?.calls ?? [];
  const topTools = (agg?.topTools ?? []).slice(0, 8);
  const topOrgs = (agg?.topOrgs ?? []).slice(0, 8);
  const hot = (agg?.hotKeysLastHour ?? []).slice(0, 8);
  const cols = "minmax(0,.8fr) minmax(0,1.2fr) minmax(0,1.9fr) minmax(0,1fr) 72px minmax(0,.6fr)";
  return (
    <>
      <PageHead title="Calls" />
      <div className="grid items-start gap-4" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 280px), 1fr))" }}>
        <Section title="Top tools, 24 h">
          {topTools.length === 0 && <Blank>No call in the last 24 hours.</Blank>}
          <Lines>
            {topTools.map((t) => (
              <Line key={t.toolName} title={t.toolName} right={`${fmtNum(t.calls)} · ${t.errors} err · ${Math.round(t.avgMs)} ms`}>
                <span className="font-mono text-[12.5px]">{t.toolName}</span>
              </Line>
            ))}
          </Lines>
        </Section>
        <Section title="Top orgs, 24 h">
          {topOrgs.length === 0 && <Blank>No call in the last 24 hours.</Blank>}
          <Lines>
            {topOrgs.map((o) => (
              <Line key={o.orgId} right={`${fmtNum(o.calls)} · ${o.errors} err`}>
                <RowLink href={`/admin/orgs/${o.orgId}`} look="mono">
                  {short(o.orgId)}
                </RowLink>
              </Line>
            ))}
          </Lines>
        </Section>
        <Section title="Hot URLs, last hour">
          {hot.length === 0 && <Blank>quiet</Blank>}
          <Lines>
            {hot.map((k) => (
              <Line key={k.keyId} right={fmtNum(k.calls)}>
                <RowLink href={`/admin/environments/${k.envId}`} look="mono">
                  env {short(k.envId)}
                </RowLink>
              </Line>
            ))}
          </Lines>
        </Section>
      </div>
      <Section title="Call log" lift="blue" className="mt-4">
        <CallsFilter initial={sp} />
        <Grid cols={cols} header={["Time", "Org / env", "Tool", "Agent", "Status", { label: "Latency", num: true }]} minWidth={860} label="Calls" ruled>
          {calls.map((c) => (
            <Row key={c.id} cols={cols}>
              <Cell mono clip className="text-text">
                {ago(c.ts)}
              </Cell>
              <Cell mono clip className="text-dim">
                <RowLink href={`/admin/orgs/${c.orgId}`} look="faint">
                  {short(c.orgId)}
                </RowLink>{" "}
                /{" "}
                <RowLink href={`/admin/environments/${c.envId}`} look="faint">
                  {short(c.envId)}
                </RowLink>
              </Cell>
              <Cell mono clip title={c.errorText ?? undefined}>
                {c.toolName}
              </Cell>
              <Cell clip>{c.agent}</Cell>
              <Cell>
                <CallChip status={c.status} />
              </Cell>
              <Cell num className="whitespace-nowrap">
                {c.latencyMs} ms
              </Cell>
            </Row>
          ))}
        </Grid>
        {calls.length === 0 && <Blank>{data ? "No call matches." : "The calls could not be loaded."}</Blank>}
        <Foot next={data?.nextCursor ? `/admin/calls?${new URLSearchParams({ ...Object.fromEntries(qs), cursor: data.nextCursor })}` : null}>
          <a href={`${API_URL}/v1/admin/calls/export?${qs}`} className="px-link text-[12.5px]">
            Export CSV (first 10,000)
          </a>
        </Foot>
      </Section>
    </>
  );
}
