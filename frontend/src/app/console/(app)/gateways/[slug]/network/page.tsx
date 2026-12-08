import { notFound } from "next/navigation";
import { EnvHeader } from "@/components/app/env-header";
import { NetworkPanel } from "@/components/app/network-panel";
import { serverApi } from "@/lib/server-api";
import type { EnvView, Machine } from "@/lib/types";

export default async function EnvNetwork({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const [attached, all] = await Promise.all([
    serverApi<{ machines: Machine[] }>(`/v1/environments/${slug}/machines`).catch(() => ({ machines: [] as Machine[] })),
    serverApi<{ machines: Machine[] }>("/v1/machines").catch(() => ({ machines: [] as Machine[] })),
  ]);
  return (
    <>
      <EnvHeader view={view} tab="network" />
      <NetworkPanel slug={slug} attached={attached.machines} all={all.machines} />
    </>
  );
}
