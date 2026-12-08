"use client";

import { useState, type ButtonHTMLAttributes, type InputHTMLAttributes, type ReactNode, type Ref } from "react";
import { Pix } from "@/components/ui/pix";
import { Button } from "@/components/ui/primitives";
import { sprite } from "@/lib/pixels";

// What the gateway tabs share beyond the primitives: the entrance of a new
// row, the pixel checkbox and switch, the search field, the filter chips.

/** The entrance of a row a refresh just brought. */
export const ROW_IN = { animation: "xd-drop 0.3s steps(4), xd-flash 1.2s steps(6)" };
/** The entrance of a panel a click just opened. */
export const PANEL_IN = { animation: "px-in 0.3s steps(4) both" };

/** Column heads in the pixel voice, for rows that are not a table. */
export const HEADS = "font-pixel text-[12.5px] font-medium uppercase leading-none tracking-[0.05em] text-dim";

const STAR = sprite(["...#...", "...#...", "#######", ".#####.", "..###..", ".##.##.", ".#...#."]);

const NONE: ReadonlySet<string> = new Set();

/** The ids a refresh brought since the list was last rendered: none on the first render. */
export function useFresh(ids: string[]): ReadonlySet<string> {
  const key = ids.join("\n");
  const [seen, setSeen] = useState<{ key: string; ids: string[]; fresh: ReadonlySet<string> }>({ key, ids, fresh: NONE });
  if (seen.key !== key) {
    const known = new Set(seen.ids);
    setSeen({ key, ids, fresh: new Set(ids.filter((id) => !known.has(id))) });
  }
  return seen.fresh;
}

/** An error under a form or a row: the red lamp and the message. */
export function ErrorLine({ children, className = "" }: { children: ReactNode; className?: string }) {
  return (
    <p role="alert" className={`m-0 flex items-baseline gap-1.5 text-[12.5px] font-medium leading-[1.45] text-bad ${className}`}>
      <span className="px-lamp px-lamp-bad" aria-hidden="true" />
      <span className="min-w-0">{children}</span>
    </p>
  );
}

/** A GitHub star count: the pixel star and the figure. */
export function Stars({ children }: { children: ReactNode }) {
  return (
    <span className="inline-flex flex-none items-center gap-1 font-mono text-[12px] text-dim">
      <Pix sprite={STAR} scale={1} />
      {children}
    </span>
  );
}

/** A checkbox in the pixel look, with its label. */
export function Check({ children, className = "", ...props }: Omit<InputHTMLAttributes<HTMLInputElement>, "type"> & { children: ReactNode }) {
  return (
    <label className={`flex cursor-pointer items-start gap-2.5 text-[13.5px] leading-[1.45] text-ink ${className}`}>
      <span className="relative mt-[2px] grid h-4 w-4 flex-none place-items-center">
        <input type="checkbox" className="peer absolute inset-0 m-0 h-4 w-4 cursor-pointer appearance-none rounded-[3px] border-[1.5px] border-ink bg-paper checked:bg-ink disabled:cursor-not-allowed disabled:border-dashed disabled:border-dim" {...props} />
        <Pix name="check" scale={1} className="pointer-events-none relative hidden text-paper peer-checked:block" />
      </span>
      <span className="min-w-0">{children}</span>
    </label>
  );
}

/** A switch for a setting that applies at once: an ink track, the blue block on the right when on. */
export function Switch({ checked, onChange, disabled, label, title, children, className = "" }: { checked: boolean; onChange: (on: boolean) => void; disabled?: boolean; label?: string; title?: string; children?: ReactNode; className?: string }) {
  const control = (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      title={title}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`flex h-[18px] w-[34px] flex-none cursor-pointer items-center rounded-[4px] border-[1.5px] border-ink p-0 px-[1.5px] disabled:cursor-not-allowed disabled:border-dashed disabled:border-dim ${checked ? "justify-end bg-ink" : "justify-start bg-paper"} ${children ? "" : className}`}
    >
      <span aria-hidden="true" className={`h-3 w-3 ${checked ? "bg-accent" : "bg-ink"}`} />
    </button>
  );
  if (!children) return control;
  return (
    <label className={`inline-flex cursor-pointer items-center gap-2.5 text-[13.5px] leading-[1.35] text-ink ${className}`}>
      {control}
      <span className="min-w-0">{children}</span>
    </label>
  );
}

/** The search field: the pixel magnifier and a bare input, in the field look. */
export function SearchField({ className = "", inputRef, ...props }: Omit<InputHTMLAttributes<HTMLInputElement>, "type"> & { inputRef?: Ref<HTMLInputElement> }) {
  return (
    <label className={`px-field flex cursor-text items-center gap-[9px] ${className}`}>
      <Pix name="search" className="text-ink" />
      <input ref={inputRef} type="search" className="flex-1 text-ellipsis p-0 font-mono text-[12.5px] text-ink placeholder:text-dim" {...props} />
    </label>
  );
}

/** A filter chip: ink when it is the one applied. */
export function Pick({ on, className = "", children, ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { on: boolean }) {
  return (
    <button type="button" aria-pressed={on} className={`flex h-6 flex-none cursor-pointer items-center rounded-[5px] border-[1.5px] border-ink px-[7px] text-[12px] font-semibold leading-none ${on ? "bg-ink text-paper" : "bg-paper text-ink hover:bg-ground"} ${className}`} {...props}>
      {children}
    </button>
  );
}

/** The foot of a paged list: where the page stands, and the two steps. */
export function Pager({ range, previous, next, onPrevious, onNext }: { range: string; previous: string; next: string; onPrevious?: () => void; onNext?: () => void }) {
  return (
    <div className="flex min-h-8 flex-wrap items-center justify-between gap-x-4 gap-y-2 border-t-[1.5px] border-ink bg-ground px-3.5 py-2">
      <span className="font-mono text-[12px] text-text">{range}</span>
      <span className="flex gap-1.5">
        <Button variant="outline" size="sm" disabled={!onPrevious} onClick={onPrevious}>
          {previous}
        </Button>
        <Button variant="outline" size="sm" disabled={!onNext} onClick={onNext}>
          {next}
        </Button>
      </span>
    </div>
  );
}

/** The cross that closes a panel, at the right of its head. */
export function CloseButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button type="button" aria-label={label} title={label} onClick={onClick} className="grid h-6 w-6 flex-none cursor-pointer place-items-center rounded-[5px] border-[1.5px] border-transparent bg-transparent p-0 text-text hover:border-ink hover:bg-paper hover:text-ink">
      <Pix name="x" />
    </button>
  );
}

/** The monogram of a person: the first letters of the name, else of the address. */
export function initials(name: string, email: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  if (words.length > 1) return (words[0][0] + words[1][0]).toUpperCase();
  return (words[0] ?? email).slice(0, 2).toUpperCase();
}
