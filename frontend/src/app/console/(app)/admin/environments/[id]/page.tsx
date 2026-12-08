import { notFound } from "next/navigation";
import { Blank, CallChip, Fact, Line, Lines, PageHead, RowLink, Section, State } from "@/components/admin/bits";
import { EnvAdminActions } from "@/components/admin/env-actions";
import { Chip, ago, fmtDate } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";
import { statusLabel } from "@/lib/types";

type Detail = {
  environment: { id: string; name: string; slug: string; orgId: string; createdAt: string; suspendedAt: string | null; suspendedReason: string | null; toolPrefixMode: string; callTimeoutMs: number };
  org: { id: string; name: string; planCode: string } | null;
  tools: { id: string; alias: string; label: string; url: string; authMode: string; status: string; statusReason: string; toolCount: number; lastProbeAt: string | null }[];
  secrets: { id: string; name: string; createdAt: string; lastUsedAt: string | null; usedBy: string[] }[];
  keys: { id: string; kind: string; tokenPrefix: string; userId: string | null; lastUsedAt: string | null; createdAt: string }[];
  recentCalls: { id: number; ts: string; toolName: string; agent: string; status: string; latencyMs: number; errorText: string | null }[];
  calls24h: { total: number; errors: number; p95: number } | null;
};

export default async function AdminEnvironment({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const d = await adminGet<Detail>(`/v1/admin/environments/${id}`);
  if (!d) notFound();
  const e = d.environment;
  return (
    <>
      <PageHead
        title={e.name}
        crumbs={[{ href: "/admin/environments", label: "Environments" }, { label: e.slug }]}
        chips={e.suspendedAt ? <Chip tone="warn">paused</Chip> : <Chip tone="good">active</Chip>}
        facts={
          <>
            <span>
              <span className="mr-1.5">org</span>
              <RowLink href={`/admin/orgs/${e.orgId}`}>{d.org?.name ?? e.orgId}</RowLink>
            </span>
            <Fact label="created">{fmtDate(e.createdAt)}</Fact>
            <Fact label="prefix">{e.toolPrefixMode}</Fact>
            <Fact label="timeout">{e.callTimeoutMs} ms</Fact>
            <Fact label="24 h">
              {d.calls24h?.total ?? 0} calls, {d.calls24h?.errors ?? 0} errors
            </Fact>
            {e.suspendedAt && (
              <Fact label="paused" className="text-warn">
                {e.suspendedReason}
              </Fact>
            )}
          </>
        }
      />
      <EnvAdminActions env={e} />
      <div className="mt-4 grid items-start gap-4 md:grid-cols-2">
        <div className="grid min-w-0 gap-4">
          <Section title="Tools" count={d.tools.length}>
            {d.tools.length === 0 && <Blank>None.</Blank>}
            <Lines>
              {d.tools.map((t) => (
                <Line
                  key={t.id}
                  title={t.statusReason || undefined}
                  right={`${t.toolCount} tools · ${ago(t.lastProbeAt)}`}
                  actions={<State value={t.status}>{statusLabel(t.status)}</State>}
                  below={
                    <>
                      {t.url}
                      {t.statusReason ? ` — ${t.statusReason}` : ""}
                    </>
                  }
                >
                  <span className="font-mono text-[12.5px]">{t.alias}</span> <span className="font-mono text-[12px] text-dim">· {t.authMode}</span>
                </Line>
              ))}
            </Lines>
          </Section>
          <Section title="Secrets (names only)" count={d.secrets.length}>
            {d.secrets.length === 0 && <Blank>None.</Blank>}
            <Lines>
              {d.secrets.map((s) => (
                <Line key={s.id} right={`${s.usedBy.join(", ") || "unused"} · used ${ago(s.lastUsedAt)}`}>
                  <span className="font-mono text-[12.5px]">{s.name}</span>
                </Line>
              ))}
            </Lines>
          </Section>
          <Section title="URL tokens" count={d.keys.length}>
            {d.keys.length === 0 && <Blank>None.</Blank>}
            <Lines>
              {d.keys.map((k) => (
                <Line
                  key={k.id}
                  right={
                    <>
                      {k.userId ? (
                        <RowLink href={`/admin/users/${k.userId}`} look="faint">
                          {k.userId.slice(0, 8)}
                        </RowLink>
                      ) : (
                        "—"
                      )}{" "}
                      · used {ago(k.lastUsedAt)}
                    </>
                  }
                >
                  <span className="font-mono text-[12.5px]">{k.tokenPrefix}</span> <span className="font-mono text-[12px] text-dim">· {k.kind}</span>
                </Line>
              ))}
            </Lines>
          </Section>
        </div>
        <Section title="Recent calls" count={d.recentCalls.length}>
          {d.recentCalls.length === 0 && <Blank>None.</Blank>}
          <Lines>
            {d.recentCalls.map((c) => (
              <Line key={c.id} title={c.errorText ?? undefined} right={`${c.latencyMs} ms · ${ago(c.ts)}`} actions={<CallChip status={c.status} />} below={c.errorText}>
                <span className="font-mono text-[12.5px]">{c.toolName}</span> <span className="text-dim">· {c.agent}</span>
              </Line>
            ))}
          </Lines>
        </Section>
      </div>
    </>
  );
}
