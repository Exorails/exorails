import { Blank, Cell, Foot, Grid, LEAD, PageHead, PickLink, Picks, Row, RowLink, Section, State, Toolbar } from "@/components/admin/bits";
import { Search } from "@/components/admin/shell";
import { Chip, ago, fmtNum } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

type O = { id: string; name: string; kind: string; planCode: string; planState: string; createdAt: string; members: number; envs: number; callsMonth: number };

export default async function AdminOrgs({ searchParams }: { searchParams: Promise<{ q?: string; plan?: string; state?: string; cursor?: string }> }) {
  const sp = await searchParams;
  const qs = new URLSearchParams();
  for (const k of ["q", "plan", "state", "cursor"] as const) if (sp[k]) qs.set(k, sp[k]!);
  const data = await adminGet<{ orgs: O[]; nextCursor: string }>(`/v1/admin/orgs?${qs}`);
  const orgs = data?.orgs ?? [];
  const cols = "minmax(0,2.4fr) minmax(0,.9fr) minmax(0,.9fr) minmax(0,.6fr) minmax(0,.5fr) minmax(0,1fr) minmax(0,.8fr)";
  return (
    <>
      <PageHead title="Organizations" />
      <Section title="All organizations" lift="blue">
        <Toolbar>
          <Search placeholder="Search by name, member email, id or Stripe customer" value={sp.q} />
          <Picks label="Filter by plan or state">
            {["", "free", "pro", "team", "enterprise"].map((p) => (
              <PickLink key={p} href={p ? `/admin/orgs?plan=${p}` : "/admin/orgs"} on={(sp.plan ?? "") === p}>
                {p || "all plans"}
              </PickLink>
            ))}
            <span aria-hidden="true" className="mx-1 h-4 border-l-[1.5px] border-dashed border-dim" />
            {["past_due", "suspended"].map((s) => (
              <PickLink key={s} href={`/admin/orgs?state=${s}`} on={sp.state === s}>
                {s.replace("_", " ")}
              </PickLink>
            ))}
          </Picks>
        </Toolbar>
        <Grid cols={cols} header={["Organization", "Plan", "State", { label: "Members", num: true }, { label: "Envs", num: true }, { label: "Calls, month", num: true }, "Created"]} minWidth={860} label="Organizations" ruled>
          {orgs.map((o) => (
            <Row key={o.id} cols={cols}>
              <Cell clip className="flex items-baseline gap-2">
                <RowLink href={`/admin/orgs/${o.id}`} className={LEAD}>
                  {o.name}
                </RowLink>
                <span className="truncate font-mono text-[12px] text-dim">
                  {o.kind} · {o.id.slice(0, 8)}
                </span>
              </Cell>
              <Cell>
                <Chip className="font-pixel uppercase tracking-[0.04em]">{o.planCode}</Chip>
              </Cell>
              <Cell>
                <State value={o.planState} />
              </Cell>
              <Cell num>{o.members}</Cell>
              <Cell num>{o.envs}</Cell>
              <Cell num>{fmtNum(o.callsMonth)}</Cell>
              <Cell clip className="text-dim">
                {ago(o.createdAt)}
              </Cell>
            </Row>
          ))}
        </Grid>
        {orgs.length === 0 && <Blank>{data ? "No organization matches." : "The organizations could not be loaded."}</Blank>}
        <Foot next={data?.nextCursor ? `/admin/orgs?${new URLSearchParams({ ...Object.fromEntries(qs), cursor: data.nextCursor })}` : null} />
      </Section>
    </>
  );
}
