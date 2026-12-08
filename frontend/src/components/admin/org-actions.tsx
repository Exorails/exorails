"use client";

import { useState } from "react";
import type { OrgDetail } from "@/app/console/(app)/admin/orgs/[id]/page";
import { Blank, DANGER, Line, Lines, Section } from "./bits";
import { useAdmin } from "./shell";
import { Button, Field, Input, Select, Textarea } from "@/components/ui/primitives";

const fields = ["included_calls", "max_envs", "max_tools_per_env", "max_skills_per_env", "call_cap", "call_log_retention_hours", "seats"];

export function OrgActions({ detail }: { detail: OrgDetail }) {
  const { call, toast } = useAdmin();
  const o = detail.org;
  const base = `/v1/admin/orgs/${o.id}`;
  const [plan, setPlan] = useState(o.planCode);
  const [interval, setInterval] = useState(o.billingInterval);
  const [ov, setOv] = useState({ field: "max_envs", value: "", reason: "" });
  const [cap, setCap] = useState(o.spendCapCents !== null ? String(o.spendCapCents / 100) : "");
  const [note, setNote] = useState("");
  return (
    <div className="grid items-start gap-4" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 300px), 1fr))" }}>
      <Section title="Plan and access">
        <div className="grid gap-3.5 px-3.5 py-3.5">
          <Field label="Plan (comped / Enterprise)" htmlFor="org-plan">
            <div className="flex flex-wrap gap-2">
              <Select id="org-plan" value={plan} onChange={(e) => setPlan(e.target.value)} className="min-w-[110px] flex-1">
                {["free", "pro", "team", "enterprise"].map((p) => (
                  <option key={p}>{p}</option>
                ))}
              </Select>
              <Select aria-label="Billing interval" value={interval} onChange={(e) => setInterval(e.target.value)} className="min-w-[96px] flex-1">
                <option value="month">month</option>
                <option value="year">year</option>
              </Select>
              <Button variant="outline" className="min-h-[34px]" onClick={() => call(`${base}/plan`, { method: "PUT", body: { plan, interval } }, "Plan updated")}>
                Set plan
              </Button>
            </div>
          </Field>
          <Field label="Spend cap" htmlFor="org-cap">
            <div className="flex gap-2">
              <Input id="org-cap" mono type="number" value={cap} onChange={(e) => setCap(e.target.value)} placeholder="no cap" className="min-w-0 flex-1" />
              <Button variant="outline" className="min-h-[34px]" onClick={() => call(`${base}/spend-cap`, { method: "PUT", body: { spendCapCents: cap.trim() === "" ? null : Math.round(Number(cap) * 100) } }, "Cap updated")}>
                Save
              </Button>
            </div>
          </Field>
        </div>
        <div className="px-rule flex flex-wrap gap-2 px-3.5 py-3">
          {o.planState === "suspended" ? (
            <Button variant="outline" onClick={() => call(`${base}/unsuspend`, { method: "POST" }, "Organization reactivated")}>
              Reactivate
            </Button>
          ) : (
            <Button variant="outline" className={DANGER} onClick={() => confirm("Suspend this organization? Every URL answers 403.") && call(`${base}/suspend`, { method: "POST" }, "Organization suspended")}>
              Suspend
            </Button>
          )}
          <Button variant="outline" className={DANGER} onClick={() => confirm("Revoke every session, token and URL of this organization?") && call(`${base}/revoke-all`, { method: "POST" }, "Everything revoked")}>
            Revoke all
          </Button>
        </div>
      </Section>
      <Section title="Limit overrides" count={detail.overrides.length}>
        {detail.overrides.length === 0 && <Blank>None.</Blank>}
        <Lines>
          {detail.overrides.map((x) => (
            <Line
              key={x.field}
              actions={
                <Button variant="outline" size="sm" className={DANGER} onClick={() => call(`${base}/limits/${x.field}`, { method: "DELETE" }, "Override removed")}>
                  Remove
                </Button>
              }
            >
              <span className="font-mono text-[12.5px]">
                {x.field} = {x.valueInt}
              </span>
              {x.reason && <span className="text-dim"> · {x.reason}</span>}
            </Line>
          ))}
        </Lines>
        <div className="px-rule grid gap-2.5 px-3.5 py-3.5">
          <div className="grid gap-2" style={{ gridTemplateColumns: "minmax(0,1.4fr) minmax(0,1fr)" }}>
            <Select aria-label="Limit" value={ov.field} onChange={(e) => setOv({ ...ov, field: e.target.value })}>
              {fields.map((f) => (
                <option key={f}>{f}</option>
              ))}
            </Select>
            <Input aria-label="Value" mono type="number" value={ov.value} onChange={(e) => setOv({ ...ov, value: e.target.value })} placeholder="-1 = ∞" />
          </div>
          <Input aria-label="Reason" value={ov.reason} onChange={(e) => setOv({ ...ov, reason: e.target.value })} placeholder="Reason (shown in audit)" />
          <Button
            variant="outline"
            className="justify-self-start"
            disabled={ov.value === ""}
            onClick={async () => {
              const res = await call<{ ok: boolean; warning?: string }>(`${base}/limits`, { method: "PUT", body: { field: ov.field, value: Number(ov.value), reason: ov.reason } }, "Override saved");
              if (res?.warning) toast(res.warning);
            }}
          >
            Save override
          </Button>
        </div>
      </Section>
      <Section title="Support note">
        <div className="grid gap-2.5 px-3.5 py-3.5">
          <Textarea aria-label="Support note" value={note} onChange={(e) => setNote(e.target.value)} placeholder="What happened, what was promised…" />
          <Button
            variant="outline"
            className="justify-self-start"
            disabled={!note.trim()}
            onClick={async () => {
              if (await call(`${base}/notes`, { method: "POST", body: { body: note } }, "Note added")) setNote("");
            }}
          >
            Add note
          </Button>
        </div>
      </Section>
    </div>
  );
}
