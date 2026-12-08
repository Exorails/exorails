import { Blank, Line, Lines, PageHead, RowLink, Section, Spark, Stat, Stats, State } from "@/components/admin/bits";
import { Empty, ago, fmtNum, money } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

type Overview = {
  counts: { signups24h: number; signups7d: number; signups30d: number; users: number; orgs: number; paidOrgs: number; envs: number; toolServers: number; unreachable: number; needsAuth: number };
  signupsPerDay: { day: string; count: number }[];
  callsPerDay: { day: string; count: number }[];
  calls24h: { total: number; errors: number; p95: number } | null;
  callsByStatus24h: { status: string; calls: number }[];
  recentUsers: { id: string; email: string; name: string; createdAt: string }[];
  revenue: { activePaid: number; pastDue: number; mrrCents: number; canceled30d: number } | null;
  pastDue: { orgId: string; orgName: string; status: string }[];
  failedJobs: { job: string; error: string | null; startedAt: string }[];
  gateway: { url: string; ok: boolean; version?: string; error?: string }[];
};

export default async function AdminOverview() {
  const o = await adminGet<Overview>("/v1/admin/overview");
  if (!o)
    return (
      <>
        <PageHead title="Overview" tag="Customers and platform" />
        <Empty className="!mt-0">Overview unavailable.</Empty>
      </>
    );
  const issues = o.counts.unreachable + o.counts.needsAuth;
  return (
    <>
      <PageHead title="Overview" tag="Customers and platform" />
      <Stats>
        <Stat label="Signups 24 h" value={o.counts.signups24h} sub={`${o.counts.signups7d} in 7 d · ${o.counts.signups30d} in 30 d`} />
        <Stat label="Users" value={fmtNum(o.counts.users)} sub={`${fmtNum(o.counts.orgs)} orgs · ${o.counts.paidOrgs} paid`} />
        <Stat label="MRR" value={o.revenue ? money(o.revenue.mrrCents) : "—"} sub={o.revenue ? `${o.revenue.activePaid} active · ${o.revenue.pastDue} past due` : ""} />
        <Stat label="Calls 24 h" value={fmtNum(o.calls24h?.total ?? 0)} sub={`${fmtNum(o.calls24h?.errors ?? 0)} errors · p95 ${o.calls24h?.p95 ?? 0} ms`} />
        <Stat label="Environments" value={fmtNum(o.counts.envs)} sub={`${fmtNum(o.counts.toolServers)} servers`} />
        <Stat label="Upstream issues" value={issues} tone={issues > 0 ? "bad" : undefined} sub={`${o.counts.unreachable} unreachable · ${o.counts.needsAuth} need auth`} />
      </Stats>
      <div className="mt-4 grid items-start gap-4 md:grid-cols-2">
        <Section title="Signups, 30 days">
          <div className="px-3.5 pb-3.5 pt-4">
            <Spark points={o.signupsPerDay} label="Signups per day" />
          </div>
        </Section>
        <Section title="Calls, 30 days">
          <div className="px-3.5 pb-3.5 pt-4">
            <Spark points={o.callsPerDay} label="Calls per day" />
          </div>
        </Section>
      </div>
      <div className="mt-4 grid items-start gap-4 md:grid-cols-2">
        <div className="grid min-w-0 gap-4">
          <Section title="Gateway replicas" count={o.gateway.length}>
            {o.gateway.length === 0 && <Blank>No GATEWAY_INTERNAL_URLS configured.</Blank>}
            <Lines>
              {o.gateway.map((g) => (
                <Line key={g.url} right={g.ok ? (g.version ?? "") : <span className="text-bad">{g.error ?? "down"}</span>} actions={<State value={g.ok ? "ok" : "down"} live={g.ok} />}>
                  <span className="font-mono text-[12.5px]">{g.url}</span>
                </Line>
              ))}
            </Lines>
          </Section>
          <Section title="Calls by status, 24 h">
            {o.callsByStatus24h.length === 0 && <Blank>No call in the last 24 hours.</Blank>}
            <Lines>
              {o.callsByStatus24h.map((s) => (
                <Line key={s.status} right={<span className="text-[12.5px] tabular-nums text-ink">{fmtNum(s.calls)}</span>}>
                  <State value={s.status} tone={s.status === "ok" ? "good" : "bad"} />
                </Line>
              ))}
            </Lines>
          </Section>
        </div>
        <div className="grid min-w-0 gap-4">
          <Section title="Alerts" count={o.pastDue.length + o.failedJobs.length}>
            {o.pastDue.length === 0 && o.failedJobs.length === 0 && <Blank>Nothing to report.</Blank>}
            <Lines>
              {o.pastDue.map((p) => (
                <Line key={p.orgId} actions={<State value="past_due" />}>
                  <RowLink href={`/admin/orgs/${p.orgId}`}>{p.orgName}</RowLink>
                </Line>
              ))}
              {o.failedJobs.map((j) => (
                <Line key={j.job} right={<span className="text-bad">{j.error}</span>}>
                  job <span className="font-mono text-[12.5px]">{j.job}</span> failed {ago(j.startedAt)}
                </Line>
              ))}
            </Lines>
          </Section>
          <Section title="Recent signups">
            {o.recentUsers.length === 0 && <Blank>No signup yet.</Blank>}
            <Lines>
              {o.recentUsers.map((u) => (
                <Line key={u.id} right={ago(u.createdAt)}>
                  <RowLink href={`/admin/users/${u.id}`}>{u.email}</RowLink>
                </Line>
              ))}
            </Lines>
          </Section>
        </div>
      </div>
    </>
  );
}
