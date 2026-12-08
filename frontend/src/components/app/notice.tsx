import type { ReactNode } from "react";
import { Pix } from "@/components/ui/pix";
import type { PixName } from "@/lib/pixels";

const tones = { accent: "text-accent", warn: "text-warn", bad: "text-bad" };

/** A line the page must not miss: an announcement, a paused gateway, a URL about to expire. */
export function Notice({ children, icon = "packet", tone = "accent", className = "" }: { children: ReactNode; icon?: PixName; tone?: keyof typeof tones; className?: string }) {
  return (
    <div className={`flex items-start gap-2.5 rounded-[10px] border-[1.5px] border-ink bg-ground px-3.5 py-2.5 text-[13px] leading-[1.5] text-ink ${className}`}>
      <Pix name={icon} className={`mt-[4px] ${tones[tone]}`} />
      <div className="min-w-0">{children}</div>
    </div>
  );
}
