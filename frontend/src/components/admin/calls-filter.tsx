"use client";

import { useRouter } from "next/navigation";
import { Button, Input, Select } from "@/components/ui/primitives";

/** The filter of the call log: each field goes to the address, which the page reads. */
export function CallsFilter({ initial }: { initial: Record<string, string | undefined> }) {
  const router = useRouter();
  return (
    <form
      role="search"
      aria-label="Filter the calls"
      className="grid items-end gap-2 px-3.5 py-2.5"
      style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 132px), 1fr))" }}
      onSubmit={(e) => {
        e.preventDefault();
        const fd = new FormData(e.currentTarget);
        const qs = new URLSearchParams();
        for (const [k, v] of fd.entries()) if (typeof v === "string" && v) qs.set(k, v);
        router.push(`/admin/calls?${qs}`);
      }}
    >
      <Input mono name="org" defaultValue={initial.org} placeholder="org id" aria-label="Organization id" />
      <Input mono name="env" defaultValue={initial.env} placeholder="env id" aria-label="Environment id" />
      <Input mono name="tool" defaultValue={initial.tool} placeholder="tool name" aria-label="Tool name" />
      <Select name="status" defaultValue={initial.status ?? ""} aria-label="Status">
        <option value="">any status</option>
        {["ok", "error", "upstream_error", "timeout", "auth", "quota", "forbidden"].map((s) => (
          <option key={s}>{s}</option>
        ))}
      </Select>
      <Input mono name="since" defaultValue={initial.since} placeholder="since 2026-09-01" aria-label="Since (date)" />
      <Button type="submit" variant="outline" className="min-h-[34px]">
        Filter
      </Button>
    </form>
  );
}
