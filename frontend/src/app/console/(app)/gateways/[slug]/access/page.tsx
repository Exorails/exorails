import { notFound } from "next/navigation";
import { AccessPanel } from "@/components/app/access-panel";
import { EnvHeader } from "@/components/app/env-header";
import { serverApi } from "@/lib/server-api";
import type { EnvMemberRow, EnvView } from "@/lib/types";

export default async function Access({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const [members, me] = await Promise.all([serverApi<{ members: EnvMemberRow[] }>(`/v1/environments/${slug}/members`).catch(() => ({ members: [] as EnvMemberRow[] })), serverApi<{ user: { id: string } }>("/v1/me")]);
  return (
    <>
      <EnvHeader view={view} tab="access" />
      <AccessPanel view={view} members={members.members} me={me.user.id} />
    </>
  );
}
