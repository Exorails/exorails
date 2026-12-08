import { notFound } from "next/navigation";
import { EnvHeader } from "@/components/app/env-header";
import { SecretsPanel } from "@/components/app/secrets-panel";
import { serverApi } from "@/lib/server-api";
import type { EnvView, Secret } from "@/lib/types";

export default async function EnvSecrets({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const secrets = await serverApi<{ secrets: Secret[] }>(`/v1/environments/${slug}/secrets`);
  return (
    <>
      <EnvHeader view={view} tab="credentials" />
      <SecretsPanel slug={slug} secrets={secrets.secrets} tools={view.tools.map(({ id, alias, label, catalogId }) => ({ id, alias, label, catalogId }))} />
    </>
  );
}
