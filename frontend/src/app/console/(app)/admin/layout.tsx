import { notFound } from "next/navigation";
import { Section } from "@/components/admin/bits";
import { AdminShell } from "@/components/admin/shell";
import { LinkButton } from "@/components/ui/primitives";
import { getSession } from "@/lib/server-api";

export default async function AdminLayout({ children }: { children: React.ReactNode }) {
  const session = await getSession();
  if (!session?.user.isStaff) notFound();
  const totpOK = session.user.totpEnabled && session.session?.totpVerified;
  return (
    <AdminShell email={session.user.email}>
      {!totpOK ? (
        <Section title="Two-factor required" lift="blue" className="max-w-[560px]">
          <div className="grid justify-items-start gap-3.5 px-3.5 py-4">
            <p className="m-0 text-[14px] leading-[1.5] text-text">The admin needs an authenticator confirmed on this session.</p>
            <LinkButton href={session.user.totpEnabled ? "/login/totp?next=/admin" : "/settings"} arrow>
              {session.user.totpEnabled ? "Confirm your code" : "Enable two-factor authentication in Settings"}
            </LinkButton>
          </div>
        </Section>
      ) : (
        children
      )}
    </AdminShell>
  );
}
