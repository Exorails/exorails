import { notFound } from "next/navigation";
import { ConnectPanel } from "@/components/app/connect-panel";
import { EnvHeader } from "@/components/app/env-header";
import { MCP_URL } from "@/lib/config";
import { serverApi } from "@/lib/server-api";
import type { Account, EnvView } from "@/lib/types";

/** Connect your agent: the gateway URL, the client snippets, the access settings and the viewer's own accounts. */
export default async function Connect({ params, searchParams }: { params: Promise<{ slug: string }>; searchParams: Promise<{ connected?: string; oauth_error?: string }> }) {
  const { slug } = await params;
  const sp = await searchParams;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const [accounts, org, pubCfg] = await Promise.all([
    // The tools this gateway reads with each person's own account, and where the viewer stands with each.
    view.urlMasked ? serverApi<{ accounts: Account[] }>(`/v1/environments/${slug}/connections`).catch(() => ({ accounts: [] as Account[] })) : Promise.resolve({ accounts: [] as Account[] }),
    serverApi<{ role: string }>("/v1/org").catch(() => null),
    serverApi<{ mcpUrl?: string }>("/v1/config").catch(() => null),
  ]);
  const mcpUrl = (pubCfg?.mcpUrl || MCP_URL).replace(/\/$/, "");
  return (
    <>
      <EnvHeader view={view} tab="connect" />
      <ConnectPanel view={view} mcpUrl={mcpUrl} accounts={accounts.accounts ?? []} admin={!org || org.role !== "member"} connected={sp.connected ?? null} oauthError={sp.oauth_error ?? null} />
    </>
  );
}
