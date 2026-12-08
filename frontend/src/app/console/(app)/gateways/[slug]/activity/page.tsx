import { notFound } from "next/navigation";
import { CallsTable } from "@/components/app/calls-table";
import { EnvHeader } from "@/components/app/env-header";
import { serverApi } from "@/lib/server-api";
import type { Call, EnvView } from "@/lib/types";

export default async function EnvCalls({ params, searchParams }: { params: Promise<{ slug: string }>; searchParams: Promise<{ tool?: string }> }) {
  const { slug } = await params;
  const sp = await searchParams;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const qs = new URLSearchParams({ limit: "50" });
  if (sp.tool) qs.set("tool", sp.tool);
  const data = await serverApi<{ calls: Call[]; nextCursor: string; toolAliases: string[] }>(`/v1/environments/${slug}/calls?${qs}`);
  const stats = await serverApi<{ last24h: { total: number; errors: number; p95: number } }>(`/v1/environments/${slug}/stats?days=1`).catch(() => null);
  return (
    <>
      <EnvHeader view={view} tab="activity" />
      {/* Keyed by the filter: another tool starts another list. */}
      <CallsTable
        key={sp.tool ?? "all"}
        slug={slug}
        initial={data.calls}
        nextCursor={data.nextCursor}
        tools={view.tools.map(({ id, alias, label, catalogId }) => ({ id, alias, label, catalogId }))}
        tool={sp.tool ?? "all"}
        last24h={stats?.last24h ?? null}
        argsNotStored={!view.environment.logArguments}
      />
    </>
  );
}
