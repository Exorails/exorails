import { PageHead } from "@/components/admin/bits";
import { SkillsAdmin, type SkillStats } from "@/components/admin/skills-admin";
import { adminGet } from "@/lib/admin-api";
import type { Skill } from "@/lib/types";

export default async function AdminSkills({ searchParams }: { searchParams: Promise<{ q?: string; source?: string }> }) {
  const sp = await searchParams;
  const qs = new URLSearchParams();
  if (sp.q) qs.set("q", sp.q);
  if (sp.source) qs.set("source", sp.source);
  const data = await adminGet<{ skills: Skill[]; adoption: Record<string, number>; stats: SkillStats | null }>(`/v1/admin/skills${qs.toString() ? "?" + qs : ""}`);
  return (
    <>
      <PageHead
        title="Skills"
        tag="Platform"
        note="Procedures served to agents as tools. Exorails skills ship with the code and are rewritten on every deploy. GitHub skills are discovered nightly, pinned to the file they were read at, and a changed origin waits here as an update until you apply it. A skill is text the model follows: verify only what you have read."
      />
      <SkillsAdmin skills={data?.skills ?? []} adoption={data?.adoption ?? {}} stats={data?.stats ?? null} query={sp.q ?? ""} source={sp.source ?? ""} />
    </>
  );
}
