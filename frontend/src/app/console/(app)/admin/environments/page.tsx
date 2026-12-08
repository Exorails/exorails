import { Blank, Cell, CUT, Foot, Grid, LEAD, PageHead, Row, RowLink, Section, State, Toolbar } from "@/components/admin/bits";
import { Search } from "@/components/admin/shell";
import { ago } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

type E = { id: string; name: string; slug: string; orgId: string; orgName: string; toolsCount: number; suspendedAt: string | null; suspendedReason: string | null; createdAt: string };

export default async function AdminEnvironments({ searchParams }: { searchParams: Promise<{ q?: string; cursor?: string }> }) {
  const sp = await searchParams;
  const qs = new URLSearchParams();
  if (sp.q) qs.set("q", sp.q);
  if (sp.cursor) qs.set("cursor", sp.cursor);
  const data = await adminGet<{ environments: E[]; nextCursor: string }>(`/v1/admin/environments?${qs}`);
  const envs = data?.environments ?? [];
  const cols = "minmax(0,1.9fr) minmax(0,1.3fr) minmax(0,.4fr) minmax(0,1.2fr) minmax(0,.7fr)";
  return (
    <>
      <PageHead title="Environments" />
      <Section title="All environments" lift="blue">
        <Toolbar>
          <Search placeholder="Search by slug, name, id, org id or token prefix" value={sp.q} />
        </Toolbar>
        <Grid cols={cols} header={["Environment", "Organization", { label: "Tools", num: true }, "State", "Created"]} label="Environments" ruled>
          {envs.map((e) => (
            <Row key={e.id} cols={cols}>
              <Cell clip className="flex items-baseline gap-2">
                <RowLink href={`/admin/environments/${e.id}`} className={LEAD}>
                  {e.name}
                </RowLink>
                <span className="truncate font-mono text-[12px] text-dim">{e.slug}</span>
              </Cell>
              <Cell clip>
                <RowLink href={`/admin/orgs/${e.orgId}`} look="quiet">
                  {e.orgName}
                </RowLink>
              </Cell>
              <Cell num>{e.toolsCount}</Cell>
              <Cell className="flex items-center gap-2" title={e.suspendedReason ?? undefined}>
                <State value={e.suspendedAt ? "paused" : "active"} />
                {e.suspendedAt && <span className={`min-w-0 font-mono text-[12px] text-dim ${CUT}`}>{e.suspendedReason}</span>}
              </Cell>
              <Cell clip className="text-dim">
                {ago(e.createdAt)}
              </Cell>
            </Row>
          ))}
        </Grid>
        {envs.length === 0 && <Blank>{data ? "No environment matches." : "The environments could not be loaded."}</Blank>}
        <Foot next={data?.nextCursor ? `/admin/environments?${new URLSearchParams({ ...(sp.q ? { q: sp.q } : {}), cursor: data.nextCursor })}` : null} />
      </Section>
    </>
  );
}
