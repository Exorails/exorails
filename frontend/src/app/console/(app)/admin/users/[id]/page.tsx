import { notFound } from "next/navigation";
import { Blank, Fact, Line, Lines, PageHead, RowLink, Section } from "@/components/admin/bits";
import { UserActions } from "@/components/admin/user-actions";
import { Chip, ago, fmtDate } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

type Detail = {
  user: { id: string; email: string; name: string; emailVerified: boolean; isStaff: boolean; totpEnabled: boolean; createdAt: string; suspendedAt: string | null; suspendedReason: string | null };
  identities: { Provider: string; Email: string | null; CreatedAt: string }[];
  sessions: { ID: string; IP: string | null; UA: string | null; LastSeenAt: string }[];
  orgs: { id: string; name: string; kind: string; planCode: string; role: string }[];
  tokens: { id: string; name: string; prefix: string; lastUsedAt: string | null }[];
};

export default async function AdminUser({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const d = await adminGet<Detail>(`/v1/admin/users/${id}`);
  if (!d) notFound();
  const u = d.user;
  return (
    <>
      <PageHead
        title={u.name || u.email}
        crumbs={[{ href: "/admin/users", label: "Users" }, { label: u.id }]}
        chips={
          <>
            <Chip tone={u.isStaff ? "blue" : "ink"}>{u.isStaff ? "staff" : "customer"}</Chip>
            <Chip tone={u.emailVerified ? "good" : "warn"}>{u.emailVerified ? "verified" : "unverified"}</Chip>
            <Chip tone={u.totpEnabled ? "good" : "warn"}>{u.totpEnabled ? "2fa on" : "2fa off"}</Chip>
            {u.suspendedAt && <Chip tone="bad">suspended</Chip>}
          </>
        }
        facts={
          <>
            <Fact>{u.email}</Fact>
            <Fact label="joined">{fmtDate(u.createdAt)}</Fact>
            {u.suspendedAt && (
              <Fact label="suspended" className="text-bad">
                {u.suspendedReason}
              </Fact>
            )}
          </>
        }
      />
      <UserActions user={u} />
      <div className="mt-4 grid items-start gap-4 md:grid-cols-2">
        <div className="grid min-w-0 gap-4">
          <Section title="Organizations" count={d.orgs.length}>
            {d.orgs.length === 0 && <Blank>None.</Blank>}
            <Lines>
              {d.orgs.map((o) => (
                <Line key={o.id} right={`${o.kind} · ${o.planCode} · ${o.role}`}>
                  <RowLink href={`/admin/orgs/${o.id}`}>{o.name}</RowLink>
                </Line>
              ))}
            </Lines>
          </Section>
          <Section title="Sign-in methods">
            <Blank className="!text-text">password{d.identities.length ? ", " + d.identities.map((i) => i.Provider).join(", ") : ""}</Blank>
          </Section>
          <Section title="API tokens" count={d.tokens.length}>
            {d.tokens.length === 0 && <Blank>None.</Blank>}
            <Lines>
              {d.tokens.map((t) => (
                <Line key={t.id} right={ago(t.lastUsedAt)}>
                  {t.name} <span className="ml-1.5 font-mono text-[12px] text-dim">{t.prefix}</span>
                </Line>
              ))}
            </Lines>
          </Section>
        </div>
        <Section title="Active sessions" count={d.sessions.length}>
          {d.sessions.length === 0 && <Blank>None.</Blank>}
          <Lines>
            {d.sessions.map((s) => (
              <Line key={s.ID} title={s.UA ?? undefined} right={`${s.IP ?? ""} · ${ago(s.LastSeenAt)}`}>
                <span className="text-text">{s.UA?.slice(0, 50) ?? "unknown"}</span>
              </Line>
            ))}
          </Lines>
        </Section>
      </div>
    </>
  );
}
