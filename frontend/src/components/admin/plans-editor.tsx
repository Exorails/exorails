"use client";

import { useState } from "react";
import type { AdminPlan } from "@/app/console/(app)/admin/plans/page";
import { Section } from "./bits";
import { useAdmin } from "./shell";
import { Check } from "@/components/app/gateway-bits";
import { Button, Field, Input } from "@/components/ui/primitives";

const numeric: [keyof AdminPlan, string][] = [
  ["baseCentsMonthly", "Base, monthly (cents)"],
  ["baseCentsYearly", "Base, yearly (cents)"],
  ["includedCalls", "Included calls"],
  ["blockSize", "Block size"],
  ["blockCents", "Block price (cents)"],
  ["includedSeats", "Included seats"],
  ["extraSeatCents", "Extra seat (cents)"],
  ["maxEnvs", "Max gateways (empty = ∞)"],
  ["maxToolsPerEnv", "Max tools per gateway (empty = ∞)"],
  ["maxSkillsPerEnv", "Max skills per gateway (empty = ∞)"],
  ["callLogRetentionHours", "Call log retention (hours)"],
  ["auditRetentionDays", "Audit retention (days)"],
  ["sort", "Sort"],
];
const featureKeys = ["spend_cap", "shared_envs", "sso", "access_review", "email_support", "overage", "unlimited_calls", "self_hosted", "saml", "sla"];

function PlanForm({ plan }: { plan: AdminPlan }) {
  const { call } = useAdmin();
  const [p, setP] = useState<AdminPlan>({ ...plan, features: { ...plan.features } });
  const num = (k: keyof AdminPlan) => (p[k] === null || p[k] === undefined ? "" : String(p[k]));
  const id = (k: string) => `plan-${p.code}-${k}`;
  return (
    <Section
      title={p.name}
      head={<span className="font-mono text-[12px] text-dim">{p.code}</span>}
      action={
        <Check checked={p.public} onChange={(e) => setP({ ...p, public: e.target.checked })} className="font-mono !text-[12.5px]">
          public
        </Check>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void call(`/v1/admin/plans/${p.code}`, { method: "PUT", body: p }, `${p.name} saved`);
        }}
      >
        <div className="grid items-end gap-x-3 gap-y-3.5 px-3.5 py-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 184px), 1fr))" }}>
          <Field label="Name" htmlFor={id("name")}>
            <Input id={id("name")} value={p.name} onChange={(e) => setP({ ...p, name: e.target.value })} />
          </Field>
          <Field label="Tagline" htmlFor={id("tagline")} className="sm:col-span-2">
            <Input id={id("tagline")} value={p.tagline} onChange={(e) => setP({ ...p, tagline: e.target.value })} />
          </Field>
          {numeric.map(([k, label]) => (
            <Field key={k} label={label} htmlFor={id(k)}>
              <Input id={id(k)} mono type="number" value={num(k)} onChange={(e) => setP({ ...p, [k]: e.target.value === "" ? null : Number(e.target.value) })} />
            </Field>
          ))}
        </div>
        <div role="group" aria-labelledby={id("features")} className="px-rule px-3.5 pb-3.5 pt-3">
          <div id={id("features")} className="eyebrow mb-2.5">
            Features
          </div>
          <div className="flex flex-wrap gap-x-5 gap-y-2">
            {featureKeys.map((f) => (
              <Check key={f} checked={!!p.features[f]} onChange={(e) => setP({ ...p, features: { ...p.features, [f]: e.target.checked } })} className="font-mono !text-[12.5px]">
                {f}
              </Check>
            ))}
          </div>
          {Object.keys(p.stripePriceIds ?? {}).length > 0 && (
            <div className="mt-3 font-mono text-[12px] leading-[1.5] text-dim [overflow-wrap:anywhere]">
              Stripe:{" "}
              {Object.entries(p.stripePriceIds)
                .map(([k, v]) => `${k}=${v}`)
                .join(" · ")}
            </div>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5">
          <Button type="submit">Save {p.name}</Button>
        </div>
      </form>
    </Section>
  );
}

export function PlansEditor({ plans }: { plans: AdminPlan[] }) {
  return (
    <div className="grid gap-4">
      {plans.map((p) => (
        <PlanForm key={p.code} plan={p} />
      ))}
    </div>
  );
}
