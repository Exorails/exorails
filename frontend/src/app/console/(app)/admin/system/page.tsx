import { Blank, Line, Lines, PageHead, Section, StatCell, Stats, State } from "@/components/admin/bits";
import { JobsAdmin } from "@/components/admin/jobs-admin";
import { Meter } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

export type JobRun = { id: number; job: string; startedAt: string; finishedAt: string | null; status: string; stats: Record<string, unknown>; error: string | null; triggeredBy: string };

/** A service's health: the lamp and the word, then what it reports. */
function Health({ label, ok, word, children }: { label: string; ok: boolean; word?: string; children?: React.ReactNode }) {
  return (
    <StatCell label={label}>
      <div className="mt-1.5">
        <State value={ok ? "ok" : "down"} live={ok}>
          {word}
        </State>
      </div>
      {children && <div className="mt-1.5 font-mono text-[12px] leading-[1.45] text-text [overflow-wrap:anywhere]">{children}</div>}
    </StatCell>
  );
}

export default async function AdminSystem() {
  const [health, jobs, config] = await Promise.all([
    adminGet<Record<string, unknown>>("/v1/admin/system/health"),
    adminGet<{ last: JobRun[]; runs: JobRun[]; available: string[] }>("/v1/admin/system/jobs"),
    adminGet<Record<string, unknown>>("/v1/admin/system/config"),
  ]);
  const h = health ?? {};
  const db = (h.db ?? {}) as Record<string, unknown>;
  const redis = (h.redis ?? {}) as Record<string, unknown>;
  const gw = (h.gateway ?? []) as { url: string; ok: boolean; version?: string; error?: string }[];
  const worker = (h.worker ?? {}) as {
    ok?: boolean;
    at?: string;
    startedAt?: string;
    version?: string;
    error?: string;
    cron?: boolean;
  };
  const conns = Number(db.acquired ?? 0);
  const maxConns = Number(db.totalConns ?? 0);
  const entries = Object.entries(config ?? {});
  return (
    <>
      <PageHead title="System" tag="Platform" />
      <Stats min={200}>
        <Health label="API" ok={health !== null}>
          {String((h.api as Record<string, unknown> | undefined)?.version ?? "")} · {String(h.callsToday ?? 0)} calls today
        </Health>
        <Health label="Postgres" ok={!!db.ok}>
          {String(db.acquired ?? 0)}/{String(db.totalConns ?? 0)} conns
          {maxConns > 0 && <Meter pct={(conns / maxConns) * 100} tone={conns >= maxConns ? "bad" : "ink"} decorative className="mt-1.5 max-w-[160px]" />}
        </Health>
        <Health label="Redis" ok={!!redis.ok}>
          queue {String(redis.jobQueue ?? 0)}
        </Health>
        {gw.map((g) => (
          <Health key={g.url} label="Gateway" ok={g.ok}>
            {g.ok ? (g.version ?? "") : (g.error ?? "down")} · {g.url}
          </Health>
        ))}
        <Health label="Worker" ok={!!worker.ok}>
          {worker.ok ? `${worker.version ?? ""}${worker.cron === false ? " · cron off" : ""}` : (worker.error ?? "down")}
          {worker.startedAt && <div className="text-dim">up since {new Date(worker.startedAt).toISOString().replace("T", " ").slice(0, 16)} UTC</div>}
        </Health>
      </Stats>
      <div className="mt-4">
        <JobsAdmin last={jobs?.last ?? []} runs={jobs?.runs ?? []} available={jobs?.available ?? []} />
      </div>
      <Section title="Configuration (non-secret)" count={entries.length} className="mt-4">
        {entries.length === 0 && <Blank>{config ? "Nothing to show." : "The configuration could not be loaded."}</Blank>}
        <Lines>
          {entries.map(([k, v]) => (
            <Line key={k} title={Array.isArray(v) ? v.join(", ") : String(v)} right={<span className="text-[12.5px] text-ink">{Array.isArray(v) ? v.join(", ") : String(v)}</span>}>
              <span className="font-mono text-[12.5px] text-dim">{k}</span>
            </Line>
          ))}
        </Lines>
      </Section>
    </>
  );
}
