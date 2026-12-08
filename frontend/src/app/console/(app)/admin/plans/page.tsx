import { Blank, Line, Lines, PageHead, Section } from "@/components/admin/bits";
import { PlansEditor } from "@/components/admin/plans-editor";
import { Empty, ago } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";

export type AdminPlan = {
  code: string;
  name: string;
  tagline: string;
  baseCentsMonthly: number;
  baseCentsYearly: number;
  includedCalls: number;
  blockSize: number;
  blockCents: number;
  includedSeats: number;
  extraSeatCents: number;
  maxEnvs: number | null;
  maxToolsPerEnv: number | null;
  maxSkillsPerEnv: number | null;
  callLogRetentionHours: number;
  auditRetentionDays: number;
  features: Record<string, boolean>;
  stripePriceIds: Record<string, string>;
  public: boolean;
  sort: number;
  updatedAt: string;
};

export default async function AdminPlans() {
  const [plans, history] = await Promise.all([adminGet<{ plans: AdminPlan[] }>("/v1/admin/plans"), adminGet<{ entries: { id: number; action: string; targetId: string; ts: string; actorId: string | null }[] }>("/v1/admin/plans/history")]);
  const entries = history?.entries ?? [];
  return (
    <>
      <PageHead title="Plans" tag="Platform" note="Changes apply immediately to the pricing page, the calculator and every organization on the plan. Prices are in cents. Stripe prices are created on first checkout with lookup keys; existing ids are kept." />
      {plans === null && <Empty className="!mb-4 !mt-0">The plans could not be loaded.</Empty>}
      <PlansEditor plans={plans?.plans ?? []} />
      <Section title="History" count={entries.length} className="mt-4">
        {entries.length === 0 && <Blank>No changes yet.</Blank>}
        <Lines>
          {entries.map((h) => (
            <Line key={h.id} right={`${h.actorId?.slice(0, 8) ?? "system"} · ${ago(h.ts)}`}>
              <span className="font-mono text-[12.5px]">
                {h.action} · {h.targetId}
              </span>
            </Line>
          ))}
        </Lines>
      </Section>
    </>
  );
}
