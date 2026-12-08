"use client";

import { useRouter } from "next/navigation";
import { DANGER, Section } from "./bits";
import { useAdmin } from "./shell";
import { Button } from "@/components/ui/primitives";

export function UserActions({ user }: { user: { id: string; emailVerified: boolean; isStaff: boolean; suspendedAt: string | null } }) {
  const { call, ask } = useAdmin();
  const router = useRouter();
  const base = `/v1/admin/users/${user.id}`;
  return (
    <Section title="Actions">
      <div className="flex flex-wrap gap-2 px-3.5 py-3">
        {!user.emailVerified && (
          <Button variant="outline" onClick={() => call(`${base}/verify-email`, { method: "POST" }, "Email marked verified")}>
            Mark email verified
          </Button>
        )}
        <Button variant="outline" onClick={() => call(`${base}/reset-link`, { method: "POST" }, "Reset link emailed")}>
          Send reset link
        </Button>
        <Button variant="outline" onClick={() => call(`${base}/staff`, { method: "POST", body: { staff: !user.isStaff } }, user.isStaff ? "Staff access removed" : "Staff access granted")}>
          {user.isStaff ? "Remove staff" : "Make staff"}
        </Button>
        {user.suspendedAt && (
          <Button variant="outline" onClick={() => call(`${base}/unsuspend`, { method: "POST" }, "Account reactivated")}>
            Reactivate
          </Button>
        )}
        <Button variant="outline" className={DANGER} onClick={() => call(`${base}/revoke-sessions`, { method: "POST" }, "Sessions revoked")}>
          Revoke sessions
        </Button>
        {!user.suspendedAt && (
          <Button
            variant="outline"
            className={DANGER}
            onClick={async () => {
              const reason = await ask({ title: "Suspend this account", label: "Reason for the suspension (shown to the user)", confirm: "Suspend", danger: true, optional: true });
              if (reason === null) return;
              void call(`${base}/suspend`, { method: "POST", body: { reason } }, "Account suspended");
            }}
          >
            Suspend
          </Button>
        )}
        <Button
          variant="outline"
          className={DANGER}
          onClick={async () => {
            if (!confirm("Delete this account? Environments are destroyed and the record anonymized.")) return;
            const res = await call(base, { method: "DELETE" }, "Account deleted");
            if (res) router.push("/admin/users");
          }}
        >
          Delete
        </Button>
      </div>
    </Section>
  );
}
