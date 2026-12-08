"use client";

import { useState } from "react";
import { useAdmin } from "./shell";
import { Button, Textarea } from "@/components/ui/primitives";

export function Blocklist({ hosts }: { hosts: string[] }) {
  const { call } = useAdmin();
  const [text, setText] = useState(hosts.join("\n"));
  return (
    <div className="grid max-w-[520px] gap-2.5">
      <Textarea aria-label="Blocked hosts, one per line" value={text} onChange={(e) => setText(e.target.value)} className="font-mono text-[12.5px]" placeholder="evil.example" spellCheck={false} />
      <Button variant="outline" className="justify-self-start" onClick={() => call("/v1/admin/upstreams/blocklist", { method: "PUT", body: { hosts: text.split("\n").map((s) => s.trim()).filter(Boolean) } }, "Blocklist saved")}>
        Save blocklist
      </Button>
    </div>
  );
}
