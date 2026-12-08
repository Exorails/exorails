import { notFound } from "next/navigation";
import { Blank, CallChip, HeadNote, Line, Lines, PageHead, Section, State } from "@/components/admin/bits";
import { Chip, Empty, fmtNum } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";
import { statusLabel } from "@/lib/types";

type View = {
  org: { id: string; name: string; planCode: string };
  environments: {
    environment: { id: string; name: string; slug: string; suspendedAt: string | null };
    toolsCount: number;
    secretsCount: number;
    calls30d: number;
    tools: { id: string; alias: string; label: string; url: string; authMode: string; status: string; toolCount: number }[];
    secrets: { id: string; name: string }[];
    recentCalls: { id: number; ts: string; toolName: string; agent: string; status: string; latencyMs: number }[];
  }[];
};

export default async function AdminOrgView({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const v = await adminGet<View>(`/v1/admin/orgs/${id}/view`);
  if (!v) notFound();
  return (
    <>
      <PageHead
        title={v.org.name}
        crumbs={[{ href: "/admin/orgs", label: "Organizations" }, { href: `/admin/orgs/${id}`, label: v.org.name }, { label: "view as" }]}
        chips={
          <>
            <Chip tone="blue">read-only</Chip>
            <Chip>audited</Chip>
          </>
        }
      />
      {v.environments.length === 0 && <Empty className="!mt-0">No environments.</Empty>}
      <div className="grid gap-4">
        {v.environments.map((e) => (
          <Section
            key={e.environment.id}
            title={e.environment.name}
            head={
              <>
                <span className="min-w-0 truncate font-mono text-[12px] text-dim">{e.environment.slug}</span>
                {e.environment.suspendedAt && <Chip tone="warn">paused</Chip>}
                <HeadNote>
                  {e.toolsCount} tools · {e.secretsCount} secrets · {fmtNum(e.calls30d)} calls in 30 d
                </HeadNote>
              </>
            }
          >
            <div className="grid md:grid-cols-2">
              <div className="min-w-0 md:border-r-[1.5px] md:border-ink">
                <div className="eyebrow px-3.5 pb-1 pt-3">Tools</div>
                {e.tools.length === 0 && <Blank>None.</Blank>}
                <Lines>
                  {e.tools.map((t) => (
                    <Line key={t.id} right={`${t.authMode} · ${t.toolCount}`} actions={<State value={t.status}>{statusLabel(t.status)}</State>}>
                      <span className="font-mono text-[12.5px]">{t.alias}</span>
                    </Line>
                  ))}
                </Lines>
                <div className="px-rule px-3.5 pb-3 pt-3">
                  <div className="eyebrow mb-1.5">Secrets (names only)</div>
                  <div className="font-mono text-[12.5px] leading-[1.5] text-text [overflow-wrap:anywhere]">{e.secrets.map((s) => s.name).join(", ") || "—"}</div>
                </div>
              </div>
              <div className="min-w-0 max-md:border-t-[1.5px] max-md:border-ink">
                <div className="eyebrow px-3.5 pb-1 pt-3">Recent calls</div>
                {e.recentCalls.length === 0 && <Blank>None.</Blank>}
                <Lines>
                  {e.recentCalls.map((c) => (
                    <Line key={c.id} right={`${c.latencyMs} ms`} actions={<CallChip status={c.status} />}>
                      <span className="font-mono text-[12.5px]">{c.toolName}</span> <span className="text-dim">· {c.agent}</span>
                    </Line>
                  ))}
                </Lines>
              </div>
            </div>
          </Section>
        ))}
      </div>
    </>
  );
}
