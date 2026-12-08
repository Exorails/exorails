import { Blank, Cell, Foot, Grid, LEAD, PageHead, Row, RowLink, Section, Toolbar } from "@/components/admin/bits";
import { Search } from "@/components/admin/shell";
import { Chip, ago } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

type U = { id: string; email: string; name: string; emailVerified: boolean; isStaff: boolean; totpEnabled: boolean; createdAt: string; orgCount: number; suspendedAt: string | null };

export default async function AdminUsers({ searchParams }: { searchParams: Promise<{ q?: string; cursor?: string }> }) {
  const sp = await searchParams;
  const qs = new URLSearchParams();
  if (sp.q) qs.set("q", sp.q);
  if (sp.cursor) qs.set("cursor", sp.cursor);
  const data = await adminGet<{ users: U[]; nextCursor: string }>(`/v1/admin/users?${qs}`);
  const users = data?.users ?? [];
  const cols = "minmax(0,2.2fr) minmax(0,1.3fr) minmax(0,.4fr) minmax(0,.7fr) minmax(0,.6fr)";
  return (
    <>
      <PageHead title="Users" />
      <Section title="All users" lift="blue">
        <Toolbar>
          <Search placeholder="Search by email, name or id" value={sp.q} />
        </Toolbar>
        <Grid cols={cols} header={["User", "Flags", { label: "Orgs", num: true }, "Joined", "Id"]} label="Users" ruled>
          {users.map((u) => (
            <Row key={u.id} cols={cols}>
              <Cell clip className="flex items-baseline gap-2">
                <RowLink href={`/admin/users/${u.id}`} className={LEAD}>
                  {u.email}
                </RowLink>
                <span className="truncate text-[12.5px] text-dim">{u.name}</span>
              </Cell>
              <Cell className="flex flex-wrap gap-1">
                {u.isStaff && <Chip tone="blue">staff</Chip>}
                {u.totpEnabled && <Chip>2fa</Chip>}
                {!u.emailVerified && <Chip tone="warn">unverified</Chip>}
                {u.suspendedAt && <Chip tone="bad">suspended</Chip>}
              </Cell>
              <Cell num>{u.orgCount}</Cell>
              <Cell clip className="text-dim">
                {ago(u.createdAt)}
              </Cell>
              <Cell mono clip className="text-dim">
                {u.id.slice(0, 8)}
              </Cell>
            </Row>
          ))}
        </Grid>
        {users.length === 0 && <Blank>{data ? "No user matches." : "The users could not be loaded."}</Blank>}
        <Foot next={data?.nextCursor ? `/admin/users?${new URLSearchParams({ ...(sp.q ? { q: sp.q } : {}), cursor: data.nextCursor })}` : null} />
      </Section>
    </>
  );
}
