import { getTranslations } from "next-intl/server";
import { redirect } from "next/navigation";
import { LocaleSync } from "@/components/app/locale-sync";
import { Notice } from "@/components/app/notice";
import { Sidebar } from "@/components/app/sidebar";
import { getSession, serverApi } from "@/lib/server-api";

type EnvRow = { id: string; name: string; slug: string; urlMasked?: string };
type OrgInfo = { org: { id: string; name: string; planCode: string; kind: string }; role: string };
type Announcements = { announcements: { id: string; kind: string; text: string }[] };

/**
 * The console. Owners and admins configure the company's gateways; a member
 * sees the gateways shared with them and connects their own agents.
 */
export default async function AppLayout({ children }: { children: React.ReactNode }) {
  const session = await getSession();
  if (!session) redirect("/login");
  let envs: EnvRow[] = [];
  let org: OrgInfo | null = null;
  try {
    const [e, o] = await Promise.all([serverApi<{ environments: EnvRow[] }>("/v1/environments"), serverApi<OrgInfo>("/v1/org")]);
    org = o;
    // A member is shown the gateways they may use: those the list hands them a URL for.
    envs = o.role === "member" ? e.environments.filter((x) => !!x.urlMasked) : e.environments;
  } catch {
    /* the pages show their own errors */
  }
  const [announcements, approvals] = await Promise.all([
    serverApi<Announcements>("/v1/announcements").catch((): Announcements => ({ announcements: [] })),
    serverApi<{ pendingCount: number }>("/v1/approvals?status=pending&limit=1").catch(() => ({ pendingCount: 0 })),
  ]);
  const t = await getTranslations("console");
  return (
    <div className="flex min-h-screen items-stretch bg-paper">
      <LocaleSync locale={session.user.locale} />
      <Sidebar session={session} envs={envs} org={org} usage={null} pendingApprovals={approvals.pendingCount} showBilling={false} showAgents={false} selfHosted={true} />
      <main className="min-w-0 flex-1 px-[26px] pb-[72px] pt-5 max-md:px-4 max-md:pt-[76px]">
        <div className="mx-auto w-full max-w-[1120px]">
          {announcements.announcements.map((a) => (
            <Notice key={a.id} className="mb-4">
              {a.text}
            </Notice>
          ))}
          {!session.user.emailVerified && (
            <Notice icon="warn" tone="warn" className="mb-4">
              {t("confirmEmail")}
            </Notice>
          )}
          {children}
        </div>
      </main>
    </div>
  );
}
