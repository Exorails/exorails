import { BrowsersAdmin, BrowserWorkersAdmin } from "@/components/admin/browsers-admin";
import { Blank, Cell, Grid, PageHead, Row, Section, Stat, Stats } from "@/components/admin/bits";
import { ErrorLine } from "@/components/app/gateway-bits";
import { Chip } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";
import { fmtBytes, type AdminBrowsersOverview } from "@/lib/browser";
import { short } from "@/lib/format";

export default async function AdminBrowsers() {
  const data = await adminGet<AdminBrowsersOverview>("/v1/admin/browsers");
  const workers = data?.workers ?? [];
  const profiles = data?.profiles ?? [];
  const active = data?.activeSessions ?? [];
  const healthyWorkers = workers.filter((w) => w.enabled && w.healthy).length;
  const totalCapacity = workers.filter((w) => w.enabled && !w.draining && w.healthy).reduce((a, w) => a + w.maxSessions, 0);
  const totalArchiveBytes = profiles.reduce((acc, p) => acc + (p.archiveBytes || 0), 0);
  const humanCount = active.filter((s) => s.humanActive).length;

  const liveCols = "minmax(0,1.1fr) minmax(0,.75fr) minmax(0,.85fr) minmax(0,1.35fr) minmax(0,.55fr)";

  return (
    <>
      <PageHead title="Browsers" />
      <Stats>
        <Stat
          label="Workers healthy"
          value={workers.length === 0 ? "None" : `${healthyWorkers} / ${workers.length}`}
          tone={workers.length > 0 && healthyWorkers === 0 ? "bad" : undefined}
          sub={totalCapacity > 0 ? `${totalCapacity} session capacity` : "Add a server below"}
        />
        <Stat
          label="Active containers"
          value={active.length}
          sub={humanCount > 0 ? `${humanCount} human viewing` : "0 human viewing"}
        />
        <Stat label="Encrypted profiles" value={profiles.length} />
        <Stat label="Archive storage" value={fmtBytes(totalArchiveBytes)} sub="AES-256-GCM object storage" />
      </Stats>

      {data === null && (
        <ErrorLine className="mt-4">The isolated browser overview could not be loaded.</ErrorLine>
      )}

      <Section title="Worker servers" count={workers.length} lift="blue" className="mt-4">
        <BrowserWorkersAdmin workers={workers} jwtPublicKey={data?.jwtPublicKey} />
      </Section>

      <Section title="Live sessions" count={active.length} className="mt-5">
        {active.length === 0 ? (
          <Blank>No Chromium containers are currently running (all profiles scaled to zero).</Blank>
        ) : (
          <Grid
            cols={liveCols}
            header={["Session", "Server", "Control", "Current URL", "Active"]}
            minWidth={780}
            label="Live browser sessions"
            ruled
          >
            {active.map((s) => (
              <Row key={s.profileId} cols={liveCols}>
                <Cell clip>
                  <div className="font-semibold text-ink">{s.label || short(s.profileId)}</div>
                  <div className="font-mono text-[12px] text-dim">{short(s.profileId)}</div>
                </Cell>
                <Cell mono className="text-[12px] text-text">
                  {s.workerName || "—"}
                </Cell>
                <Cell>
                  {s.humanActive ? (
                    <Chip tone="blue" live>
                      Human in control
                    </Chip>
                  ) : s.agentsPaused ? (
                    <Chip tone="warn">Agents paused</Chip>
                  ) : (
                    <Chip tone="good" live>
                      MCP ready
                    </Chip>
                  )}
                </Cell>
                <Cell clip mono className="text-[12px] text-dim">
                  {s.currentUrl || "about:blank"}
                </Cell>
                <Cell mono>{Math.max(1, Math.round(s.activeSeconds / 60))} min</Cell>
              </Row>
            ))}
          </Grid>
        )}
      </Section>

      <Section title="All browser profiles" count={profiles.length} className="mt-5">
        <BrowsersAdmin profiles={profiles} activeSessions={active} />
      </Section>
    </>
  );
}
