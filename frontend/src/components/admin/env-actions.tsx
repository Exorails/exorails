"use client";

import { DANGER, Section } from "./bits";
import { useAdmin } from "./shell";
import { Button } from "@/components/ui/primitives";

export function EnvAdminActions({ env }: { env: { id: string; suspendedAt: string | null } }) {
  const { call, toast, ask } = useAdmin();
  const base = `/v1/admin/environments/${env.id}`;
  return (
    <Section title="Actions">
      <div className="flex flex-wrap gap-2 px-3.5 py-3">
        <Button
          variant="outline"
          onClick={async () => {
            const res = await call<{ results: { alias: string; status: string; toolCount: number }[] }>(`${base}/probe`, { method: "POST" });
            if (res) toast(res.results.map((r) => `${r.alias}: ${r.status} (${r.toolCount})`).join(" · ") || "No tools");
          }}
        >
          Probe all tools
        </Button>
        {env.suspendedAt ? (
          <Button variant="outline" onClick={() => call(`${base}/unsuspend`, { method: "POST" }, "Environment resumed")}>
            Resume
          </Button>
        ) : (
          <Button
            variant="outline"
            className={DANGER}
            onClick={async () => {
              const reason = await ask({ title: "Pause this environment", label: "Reason (abuse, legal…)", initial: "abuse", confirm: "Pause", danger: true, optional: true });
              if (reason === null) return;
              void call(`${base}/suspend`, { method: "POST", body: { reason } }, "Environment paused");
            }}
          >
            Pause (abuse)
          </Button>
        )}
        <Button variant="outline" className={DANGER} onClick={() => confirm("Revoke every URL of this environment? Holders must copy a new one from the dashboard.") && call(`${base}/rotate-all`, { method: "POST" }, "All URLs revoked")}>
          Revoke all URLs
        </Button>
      </div>
    </Section>
  );
}
