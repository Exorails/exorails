import { notFound } from "next/navigation";
import { EnvHeader } from "@/components/app/env-header";
import { GatewayOverview } from "@/components/app/gateway-overview";
import { MCP_URL } from "@/lib/config";
import { serverApi } from "@/lib/server-api";
import type { Call, EnvView } from "@/lib/types";

export default async function Overview({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const [calls, org, pubCfg] = await Promise.all([
    serverApi<{ calls: Call[] }>(`/v1/environments/${slug}/calls?limit=6`).catch(() => ({ calls: [] as Call[] })),
    serverApi<{ role: string }>("/v1/org").catch(() => null),
    serverApi<{ mcpUrl?: string }>("/v1/config").catch(() => null),
  ]);
  const mcpUrl = (pubCfg?.mcpUrl || MCP_URL).replace(/\/$/, "");
  return (
    <>
      <EnvHeader view={view} tab="overview" />
      <GatewayOverview view={view} recent={calls.calls} mcpUrl={mcpUrl} role={org?.role ?? "member"} />
    </>
  );
}
