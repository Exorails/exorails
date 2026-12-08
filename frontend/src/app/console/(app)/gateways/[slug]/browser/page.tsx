import { notFound } from "next/navigation";
import { BrowserPanel } from "@/components/app/browser-panel";
import { EnvHeader } from "@/components/app/env-header";
import type { EnvBrowserStatus } from "@/lib/browser";
import { serverApi } from "@/lib/server-api";
import type { EnvView } from "@/lib/types";

export default async function EnvBrowser({
  params,
  searchParams,
}: {
  params: Promise<{ slug: string }>;
  searchParams: Promise<{ browser?: string }>;
}) {
  const { slug } = await params;
  const sp = await searchParams;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const [status, org] = await Promise.all([
    serverApi<EnvBrowserStatus>(`/v1/environments/${slug}/browser`),
    serverApi<{ role: string }>("/v1/org").catch(() => null),
  ]);
  const isOwner = org?.role === "owner";
  return (
    <>
      <EnvHeader view={view} tab="browser" />
      <BrowserPanel slug={slug} status={status} isOwner={isOwner} checkoutState={sp.browser ?? null} />
    </>
  );
}
