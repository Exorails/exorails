import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { TeamPanel } from "@/components/app/team-panel";
import { Headline, PixTag } from "@/components/ui/primitives";
import { serverApi } from "@/lib/server-api";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("members");
  return { title: t("title") };
}

/** A member of the company; gateways counts the gateways they are listed on (assistants: the same count under its former name). */
export type Member = { userId: string; role: string; email: string; name: string; since: string; environments?: number; gateways?: number };
export type Invite = { id: string; email: string; role: string; expiresAt: string; createdAt: string };
export type TeamData = { members: Member[]; invites: Invite[]; maxSeats: number; ssoEnabled: boolean; accessReview: boolean; role: string; ssoPolicy: { provider?: string; domain?: string; githubOrg?: string } };
export type AccessKey = { id: string; envId: string; envName: string; envSlug: string; userEmail: string | null; userName: string | null; tokenPrefix: string; kind: string; lastUsedAt: string | null; createdAt: string };

export default async function TeamPage() {
  const data = await serverApi<TeamData>("/v1/team");
  const review = data.accessReview && (data.role === "owner" || data.role === "admin") ? await serverApi<{ keys: AccessKey[] }>("/v1/team/access-review").catch(() => ({ keys: [] as AccessKey[] })) : { keys: [] as AccessKey[] };
  const session = await serverApi<{ user: { id: string } }>("/v1/me");
  const t = await getTranslations("members");
  return (
    <>
      <PixTag>
        {t("count", { count: data.members.length })}
        {data.maxSeats >= 0 ? t("onPlan", { n: data.maxSeats }) : t("everyoneBilled")}
      </PixTag>
      <Headline size="28px" className="mt-0.5 font-bold leading-[1.1] tracking-[-0.03em]">
        {t("title")}
      </Headline>
      <TeamPanel data={data} keys={review.keys} me={session.user.id} />
    </>
  );
}
