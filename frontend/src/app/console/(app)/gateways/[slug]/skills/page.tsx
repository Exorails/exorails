import { notFound } from "next/navigation";
import { EnvHeader } from "@/components/app/env-header";
import { SkillsPanel } from "@/components/app/skills-panel";
import { serverApi } from "@/lib/server-api";
import type { EnvSkill, EnvView, Skill } from "@/lib/types";

export default async function EnvSkills({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  let view: EnvView;
  try {
    view = await serverApi<EnvView>(`/v1/environments/${slug}`);
  } catch {
    notFound();
  }
  const [attached, catalog, mine] = await Promise.all([
    serverApi<{ skills: EnvSkill[]; limit: number; planName: string; guides: Skill[]; connectorGuides: boolean }>(`/v1/environments/${slug}/skills`).catch(() => ({ skills: [] as EnvSkill[], limit: -1, planName: "", guides: [] as Skill[], connectorGuides: true })),
    serverApi<{ skills: Skill[]; stats?: { github: number } }>("/v1/skills").catch(() => ({ skills: [] as Skill[], stats: { github: 0 } })),
    serverApi<{ skills: Skill[] }>("/v1/org/skills").catch(() => ({ skills: [] as Skill[] })),
  ]);
  return (
    <>
      <EnvHeader view={view} tab="skills" />
      <SkillsPanel view={view} attached={attached.skills} limit={attached.limit} planName={attached.planName} catalog={catalog.skills} mine={mine.skills} community={catalog.stats?.github ?? 0} guides={attached.guides} connectorGuides={attached.connectorGuides} />
    </>
  );
}
