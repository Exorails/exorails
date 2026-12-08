import { PageHead } from "@/components/admin/bits";
import { ContentAdmin } from "@/components/admin/content-admin";
import { adminGet } from "@/lib/admin-api";

export type Entry = { id: string; slug: string; title: string; bodyMd: string; tags: string[]; publishedAt: string | null; createdAt: string };
export type Incident = { id: string; title: string; status: string; components: string[]; updates: { at: string; status: string; text: string; by?: string }[]; startedAt: string; resolvedAt: string | null };

export default async function AdminContent() {
  const [c, i] = await Promise.all([adminGet<{ entries: Entry[] }>("/v1/admin/changelog"), adminGet<{ incidents: Incident[] }>("/v1/admin/incidents")]);
  return (
    <>
      <PageHead title="Content" tag="Platform" />
      <ContentAdmin entries={c?.entries ?? []} incidents={i?.incidents ?? []} />
    </>
  );
}
