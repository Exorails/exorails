import { notFound } from "next/navigation";
import { Blank, Fact, Line, Lines, PageHead, RowLink, Section, State } from "@/components/admin/bits";
import { OrgActions } from "@/components/admin/org-actions";
import { Chip, LinkButton, Meter, ago, fmtDate, fmtNum } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

export type OrgDetail = {
  org: { id: string; name: string; kind: string; planCode: string; planState: string; billingInterval: string; spendCapCents: number | null; createdAt: string };
  members: { userId: string; role: string; email: string; name: string; since: string }[];
  usage: { calls: number; included: number; blocks: number; projectedCents: number; callCap: number; limits: { maxEnvs: number; maxToolsPerEnv: number; includedCalls: number; retentionHours: number; overridden?: string[] } } | null;
  overrides: { field: string; valueInt: number | null; reason: string; expiresAt: string | null }[];
  environments: { id: string; name: string; slug: string; toolsCount: number; calls30d: number; suspendedAt: string | null }[];
  notes: { id: string; body: string; createdAt: string; authorId: string | null }[];
};

export default async function AdminOrg({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const d = await adminGet<OrgDetail>(`/v1/admin/orgs/${id}`);
  if (!d) notFound();
  const o = d.org;
  const calls = d.usage?.calls ?? 0;
  const cap = d.usage?.callCap ?? 0;
  const callsOf = `${fmtNum(calls)} of ${cap === -1 ? "unlimited" : fmtNum(cap)}`;
  return (
    <>
      <PageHead
        title={o.name}
        crumbs={[{ href: "/admin/orgs", label: "Organizations" }, { label: o.id }]}
        chips={
          <>
            <Chip className="font-pixel uppercase tracking-[0.04em]">{o.planCode}</Chip>
            <State value={o.planState} />
          </>
        }
        facts={
          <>
            <Fact>{o.kind}</Fact>
            <Fact label="created">{fmtDate(o.createdAt)}</Fact>
          </>
        }
      >
        <LinkButton href={`/admin/orgs/${o.id}/view`} variant="outline" arrow>
          View as
        </LinkButton>
      </PageHead>
      <OrgActions detail={d} />
      <div className="mt-4 grid items-start gap-4 md:grid-cols-2">
        <div className="grid min-w-0 gap-4">
          <Section title="Usage this month">
            <div className="px-3.5 pb-3 pt-3">
              <div className="flex items-baseline justify-between gap-4 text-[13px] text-text">
                <span>Calls</span>
                <span className="text-right font-mono text-[12.5px] text-ink">{callsOf}</span>
              </div>
              {cap > 0 && <Meter pct={(calls / cap) * 100} slots={20} tone={calls >= cap ? "bad" : "accent"} label="Calls this month" valueText={callsOf} className="mt-2" />}
            </div>
            <Lines className="px-rule">
              {[
                ["Included", d.usage?.included === -1 ? "unlimited" : fmtNum(d.usage?.included ?? 0)],
              ].map(([k, v]) => (
                <Line key={k} right={<span className="text-[12.5px] text-ink">{v}</span>}>
                  <span className="text-text">{k}</span>
                </Line>
              ))}
            </Lines>
          </Section>
        </div>
        <div className="grid min-w-0 gap-4">
          <Section title="Members" count={d.members.length}>
            {d.members.length === 0 && <Blank>None.</Blank>}
            <Lines>
              {d.members.map((m) => (
                <Line key={m.userId} right={`${m.role} · ${ago(m.since)}`}>
                  <RowLink href={`/admin/users/${m.userId}`}>{m.email}</RowLink>
                </Line>
              ))}
            </Lines>
          </Section>
          <Section title="Environments" count={d.environments.length}>
            {d.environments.length === 0 && <Blank>None.</Blank>}
            <Lines>
              {d.environments.map((e) => (
                <Line key={e.id} right={`${e.toolsCount} tools · ${fmtNum(e.calls30d)} calls`} actions={e.suspendedAt ? <Chip tone="warn">paused</Chip> : undefined}>
                  <RowLink href={`/admin/environments/${e.id}`}>{e.name}</RowLink>
                </Line>
              ))}
            </Lines>
          </Section>
          <Section title="Notes" count={d.notes.length}>
            {d.notes.length === 0 && <Blank>None yet.</Blank>}
            <ul className="rows m-0 list-none border-b-0 p-0">
              {d.notes.map((n) => (
                <li key={n.id} className="px-3.5 py-2.5">
                  <div className="mb-0.5 font-mono text-[12px] text-dim">{ago(n.createdAt)}</div>
                  <div className="whitespace-pre-wrap text-[13.5px] leading-[1.5] text-text [overflow-wrap:anywhere]">{n.body}</div>
                </li>
              ))}
            </ul>
          </Section>
        </div>
      </div>
    </>
  );
}
