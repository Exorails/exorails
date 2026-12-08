import { notFound } from "next/navigation";
import { EnvHeader } from "@/components/app/env-header";
import { ToolsPanel } from "@/components/app/tools-panel";
import { serverApi } from "@/lib/server-api";
import type { CatalogEntry, EnvView, Machine } from "@/lib/types";

export default async function GatewayTools({ params, searchParams }: { params: Promise<{ slug: string }>; searchParams: Promise<{ connected?: string; oauth_error?: string }> }) {
  const { slug } = await params;
  const sp = await searchParams;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const [catalog, machines, org] = await Promise.all([
    serverApi<{ catalog: CatalogEntry[]; community?: number; egressIps?: string[] }>("/v1/catalog").catch(() => ({ catalog: [] as CatalogEntry[], community: 0, egressIps: [] as string[] })),
    serverApi<{ machines: Machine[] }>(`/v1/environments/${slug}/machines`).catch(() => ({ machines: [] as Machine[] })),
    serverApi<{ role: string }>("/v1/org").catch(() => null),
  ]);
  return (
    <>
      <EnvHeader view={view} tab="tools" />
      <ToolsPanel view={view} catalog={catalog.catalog} community={catalog.community ?? 0} egressIps={catalog.egressIps ?? []} machines={machines.machines} connected={sp.connected ?? null} oauthError={sp.oauth_error ?? null} admin={!org || org.role !== "member"} />
    </>
  );
}
