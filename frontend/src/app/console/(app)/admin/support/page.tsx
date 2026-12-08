import { PageHead } from "@/components/admin/bits";
import { SupportAdmin } from "@/components/admin/support-admin";
import { adminGet } from "@/lib/admin-api";

export type Announcement = { id: string; kind: string; text: string; audience: string; startsAt: string; endsAt: string | null };
export type Flag = { key: string; enabled: boolean; orgIds: string[]; rolloutPct: number; description: string; updatedAt: string };
export type Lead = { id: string; name: string; email: string; company: string; volume: string; needs: Record<string, boolean>; message: string; status: string; ownerId: string | null; spamScore: number; spamReasons: string; createdAt: string };

export default async function AdminSupport() {
  const [a, f, l, spam] = await Promise.all([
    adminGet<{ announcements: Announcement[] }>("/v1/admin/announcements"),
    adminGet<{ flags: Flag[] }>("/v1/admin/flags"),
    adminGet<{ leads: Lead[] }>("/v1/admin/leads"),
    adminGet<{ leads: Lead[] }>("/v1/admin/leads?status=spam"),
  ]);
  return (
    <>
      <PageHead title="Support" tag="Platform" />
      <SupportAdmin announcements={a?.announcements ?? []} flags={f?.flags ?? []} leads={l?.leads ?? []} spam={spam?.leads ?? []} />
    </>
  );
}
