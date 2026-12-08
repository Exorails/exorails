import type { ReactNode } from "react";
import { Pix } from "@/components/ui/pix";
import type { PixName } from "@/lib/pixels";

// What the agent, members, billing and settings panels share beyond the
// primitives: the note at the foot of a panel, a row of a list in a panel.

/** The line at the foot of a panel: a pixel icon and what to know. */
export function PanelNote({ icon, children, className = "" }: { icon: PixName; children: ReactNode; className?: string }) {
  return (
    <p className={`px-rule m-0 flex items-start gap-[11px] px-3.5 py-2.5 text-[13px] leading-[18px] text-dim ${className}`} style={{ textWrap: "pretty" }}>
      <span aria-hidden="true" className="grid min-h-[18px] w-[18px] flex-none place-items-center text-ink">
        <Pix name={icon} />
      </span>
      <span className="min-w-0">{children}</span>
    </p>
  );
}

/**
 * A row of a panel: what it is on the left, its value or its control on the
 * right; it wraps on a narrow panel. `roomy` is for a sentence and a button.
 */
export function PanelRow({ children, first, roomy, className = "" }: { children: ReactNode; first?: boolean; roomy?: boolean; className?: string }) {
  return <div className={`flex min-h-10 flex-wrap items-center justify-between gap-x-4 gap-y-2 px-3.5 ${roomy ? "py-3" : "py-2"} ${first ? "" : "px-rule"} ${className}`}>{children}</div>;
}
