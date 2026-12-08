"use client";

import type { JobRun } from "@/app/console/(app)/admin/system/page";
import { Blank, Line, Lines, Section, State } from "./bits";
import { useAdmin } from "./shell";
import { Button, ago } from "@/components/ui/primitives";

export function JobsAdmin({ last, runs, available }: { last: JobRun[]; runs: JobRun[]; available: string[] }) {
  const { call } = useAdmin();
  const byJob = new Map(last.map((j) => [j.job, j]));
  const recent = runs.slice(0, 30);
  return (
    <div className="grid items-start gap-4 md:grid-cols-2">
      <Section title="Jobs" count={available.length}>
        {available.length === 0 && <Blank>No job.</Blank>}
        <Lines>
          {available.map((name) => {
            const j = byJob.get(name);
            return (
              <Line
                key={name}
                title={j?.error ?? undefined}
                right={j ? `${ago(j.startedAt)}${j.finishedAt ? ` · ${Math.round((new Date(j.finishedAt).getTime() - new Date(j.startedAt).getTime()) / 1000)}s` : ""}` : undefined}
                actions={
                  <>
                    {j && <State value={j.status} />}
                    <Button variant="outline" size="sm" onClick={() => call(`/v1/admin/system/jobs/${name}/run`, { method: "POST" }, `${name} queued`)}>
                      Run now
                    </Button>
                  </>
                }
              >
                <span className="font-mono text-[12.5px]">{name}</span>
              </Line>
            );
          })}
        </Lines>
      </Section>
      <Section title="Recent runs" count={recent.length}>
        {recent.length === 0 && <Blank>No run yet.</Blank>}
        <Lines>
          {recent.map((r) => (
            <Line
              key={r.id}
              title={r.error ?? JSON.stringify(r.stats)}
              right={ago(r.startedAt)}
              actions={<State value={r.status} />}
              below={r.error ? <span className="text-bad">{r.error}</span> : Object.keys(r.stats ?? {}).length > 0 ? JSON.stringify(r.stats) : undefined}
            >
              <span className="font-mono text-[12.5px]">{r.job}</span> <span className="font-mono text-[12px] text-dim">· {r.triggeredBy}</span>
            </Line>
          ))}
        </Lines>
      </Section>
    </div>
  );
}
