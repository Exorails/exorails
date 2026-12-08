import { Blank, Cell, Foot, Grid, Line, Lines, PageHead, Row, RowLink, Section } from "@/components/admin/bits";
import { Chip, ago } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

type Staff = { id: string; email: string; name: string; totpEnabled: boolean; lastSeenAt: string | null; activeSessions: number };
type Audit = { id: number; actorId: string | null; action: string; targetType: string; targetId: string; ip: string | null; ts: string };
type AuthEvent = { userId: string; email: string; ip: string | null; ua: string | null; createdAt: string; lastSeenAt: string; totp: boolean };

export default async function AdminSecurity({ searchParams }: { searchParams: Promise<{ before?: string }> }) {
  const sp = await searchParams;
  const [staff, audit, auth] = await Promise.all([adminGet<{ staff: Staff[] }>("/v1/admin/staff"), adminGet<{ entries: Audit[] }>(`/v1/admin/audit?limit=100${sp.before ? `&before=${sp.before}` : ""}`), adminGet<{ sessions: AuthEvent[] }>("/v1/admin/auth-events")]);
  const people = staff?.staff ?? [];
  const entries = audit?.entries ?? [];
  const signIns = (auth?.sessions ?? []).slice(0, 50);
  const cols = "minmax(0,1.6fr) 84px minmax(0,.6fr) minmax(0,.7fr)";
  const acols = "minmax(0,.7fr) minmax(0,.7fr) minmax(0,1.5fr) minmax(0,1.3fr) minmax(0,.9fr)";
  return (
    <>
      <PageHead title="Security" tag="Platform" />
      <Section title="Staff accounts" count={people.length}>
        <Grid cols={cols} header={["Staff", "2FA", { label: "Sessions", num: true }, "Last seen"]} minWidth={520} label="Staff accounts">
          {people.map((s) => (
            <Row key={s.id} cols={cols}>
              <Cell clip>
                <RowLink href={`/admin/users/${s.id}`}>{s.email}</RowLink>
              </Cell>
              <Cell>
                <Chip tone={s.totpEnabled ? "good" : "bad"}>{s.totpEnabled ? "2fa on" : "2fa off"}</Chip>
              </Cell>
              <Cell num>{s.activeSessions}</Cell>
              <Cell clip className="text-dim">
                {ago(s.lastSeenAt)}
              </Cell>
            </Row>
          ))}
        </Grid>
        {people.length === 0 && <Blank>{staff ? "No staff account." : "The staff accounts could not be loaded."}</Blank>}
      </Section>
      <Section title="Admin audit log" className="mt-4">
        <Grid cols={acols} header={["When", "Actor", "Action", "Target", "IP"]} label="Admin audit log">
          {entries.map((a) => (
            <Row key={a.id} cols={acols}>
              <Cell clip className="text-dim">
                {ago(a.ts)}
              </Cell>
              <Cell mono clip>
                {a.actorId ? (
                  <RowLink href={`/admin/users/${a.actorId}`} look="mono">
                    {a.actorId.slice(0, 8)}
                  </RowLink>
                ) : (
                  "system"
                )}
              </Cell>
              <Cell mono clip>
                {a.action}
              </Cell>
              <Cell mono clip className="text-dim" title={`${a.targetType} ${a.targetId}`}>
                {a.targetType} {a.targetId.slice(0, 12)}
              </Cell>
              <Cell mono clip className="text-dim">
                {a.ip ?? ""}
              </Cell>
            </Row>
          ))}
        </Grid>
        {entries.length === 0 && <Blank>{audit ? "No entry." : "The audit log could not be loaded."}</Blank>}
        <Foot next={entries.length === 100 ? `/admin/security?before=${entries[99].id}` : null} nextLabel="Older" />
      </Section>
      <Section title="Recent sign-ins" count={signIns.length} className="mt-4">
        {signIns.length === 0 && <Blank>None.</Blank>}
        <Lines>
          {signIns.map((s, i) => (
            <Line key={i} title={s.ua ?? undefined} right={`${s.ip ?? ""} · ${ago(s.createdAt)}`} actions={<Chip tone={s.totp ? "good" : "warn"}>{s.totp ? "2fa" : "no 2fa"}</Chip>}>
              <span className="font-mono text-[12.5px]">{s.email}</span> <span className="font-mono text-[12px] text-dim">· {s.ua?.slice(0, 40)}</span>
            </Line>
          ))}
        </Lines>
      </Section>
    </>
  );
}
