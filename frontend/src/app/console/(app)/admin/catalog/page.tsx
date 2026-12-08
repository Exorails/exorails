import { PageHead } from "@/components/admin/bits";
import { CatalogAdmin, type CatalogStats } from "@/components/admin/catalog-admin";
import { adminGet } from "@/lib/admin-api";
import type { CatalogEntry } from "@/lib/types";

export default async function AdminCatalog({ searchParams }: { searchParams: Promise<{ q?: string; source?: string }> }) {
  const sp = await searchParams;
  const qs = new URLSearchParams();
  if (sp.q) qs.set("q", sp.q);
  if (sp.source) qs.set("source", sp.source);
  const data = await adminGet<{ catalog: CatalogEntry[]; adoption: Record<string, number>; stats: CatalogStats | null }>(`/v1/admin/catalog${qs.toString() ? "?" + qs : ""}`);
  return (
    <>
      <PageHead
        title="Catalog"
        tag="Platform"
        note="Curated entries show in every environment. Entries imported from the official MCP Registry are searchable from the dashboard; mark one verified to promote it. Probes record whether a server answers and which authentication it wants; logos come from the registry, the website or GitHub."
      />
      <CatalogAdmin entries={data?.catalog ?? []} adoption={data?.adoption ?? {}} stats={data?.stats ?? null} query={sp.q ?? ""} source={sp.source ?? ""} />
    </>
  );
}
