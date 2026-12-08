import Link from "next/link";
import { Fragment, type CSSProperties, type ReactNode } from "react";
import { Pix } from "@/components/ui/pix";
import { Chip, Headline, LinkButton, Panel, PanelHead, PixTag } from "@/components/ui/primitives";
import { callStatusCode } from "@/lib/types";

// What the admin pages share beyond the primitives: the page head, panels
// with a pixel head, dense grid tables, figures, state chips. No hook here,
// so server pages and client panels both use them.

export type Tone = "ink" | "blue" | "good" | "warn" | "bad";

const GOOD = new Set(["ok", "active", "ready", "online", "processed", "success", "succeeded", "done", "resolved", "paid", "won"]);
const BUSY = new Set(["running", "queued", "allocating", "ordering", "delivering", "provisioning", "pending_payment", "trialing"]);
const BAD = new Set(["error", "failed", "unreachable", "suspended", "unpaid", "timeout", "upstream_error", "quota", "forbidden", "needs_attention", "offline", "down"]);
const QUIET = new Set(["terminated", "terminating", "pooled", "canceled", "draft", "disabled", "inactive", "unknown", "new", "contacted", "qualified", "lost", "spam", "manual", "none"]);

/** The tone of a state word: green works, blue is under way, red is broken or cut, amber is everything else that waits on someone. */
export function toneOf(state: string | null | undefined): Tone {
  const s = state ?? "";
  if (GOOD.has(s)) return "good";
  if (BUSY.has(s)) return "blue";
  if (BAD.has(s)) return "bad";
  if (!s || QUIET.has(s)) return "ink";
  return "warn";
}

/** A state as a chip, led by its lamp. */
export function State({ value, tone, live, children, className = "" }: { value: string; tone?: Tone; live?: boolean; children?: ReactNode; className?: string }) {
  return (
    <Chip tone={tone ?? toneOf(value)} live={live} className={className}>
      {children ?? value.replace(/_/g, " ")}
    </Chip>
  );
}

/** A call's outcome as the status code it answered. */
export function CallChip({ status }: { status: string }) {
  return <Chip tone={status === "ok" ? "good" : "bad"}>{callStatusCode(status)}</Chip>;
}

/** Destructive buttons: the bad color, on the outline and on the hover shadow. */
export const DANGER = "enabled:border-bad enabled:text-bad [--px-btn-shadow:var(--bad)]";

export type Crumb = { href?: string; label: ReactNode };

/**
 * The head of an admin page: the tag that says whose data it shows (or the
 * way back), the title, the chips that qualify it and, on the right, its
 * actions; then a line of facts or a sentence about the page.
 */
export function PageHead({ title, tag = "Customers", crumbs, chips, children, facts, note }: { title: ReactNode; tag?: string; crumbs?: Crumb[]; chips?: ReactNode; children?: ReactNode; facts?: ReactNode; note?: ReactNode }) {
  return (
    <header className="mb-4">
      {crumbs ? (
        <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-2 text-[13px] text-dim">
          {crumbs.map((c, i) => (
            <Fragment key={i}>
              {i > 0 && <Pix name="chev" scale={1} />}
              {c.href ? (
                <Link href={c.href} className="min-w-0 truncate text-dim no-underline hover:text-ink">
                  {c.label}
                </Link>
              ) : (
                <span className="min-w-0 truncate font-mono text-[12.5px] text-ink">{c.label}</span>
              )}
            </Fragment>
          ))}
        </nav>
      ) : (
        <PixTag>{tag}</PixTag>
      )}
      <div className={`flex flex-wrap items-center gap-x-3.5 gap-y-2 ${crumbs ? "mt-1.5" : "mt-0.5"}`}>
        <Headline size="28px" className="min-w-0 font-bold leading-[1.1] tracking-[-0.03em] [overflow-wrap:anywhere]">
          {title}
        </Headline>
        {chips}
        {children && <div className="flex flex-wrap items-center gap-2 md:ml-auto">{children}</div>}
      </div>
      {facts && <div className="mt-2 flex flex-wrap items-baseline gap-x-4 gap-y-1 text-[13px] leading-[1.45] text-dim">{facts}</div>}
      {note && <p className="m-0 mt-2 max-w-[92ch] text-[13.5px] leading-[1.5] text-text">{note}</p>}
    </header>
  );
}

/** One fact of a page head: what it is, then its value in mono. */
export function Fact({ label, children, className = "" }: { label?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <span className={`min-w-0 ${className}`}>
      {label && <span className="mr-1.5">{label}</span>}
      <span className="font-mono text-[12.5px] text-ink [overflow-wrap:anywhere]">{children}</span>
    </span>
  );
}

/** A panel with its pixel head. */
export function Section({ title, count, action, head, children, className = "", lift, as }: { title: ReactNode; count?: ReactNode; action?: ReactNode; head?: ReactNode; children: ReactNode; className?: string; lift?: boolean | "blue"; as?: "h2" | "h3" }) {
  return (
    <Panel size="sm" lift={lift} className={`min-w-0 ${className}`}>
      <PanelHead title={title} count={count} action={action} as={as}>
        {head}
      </PanelHead>
      {children}
    </Panel>
  );
}

/** What a panel head says next to its title: a muted remark, pushed to the right. */
export function HeadNote({ children }: { children: ReactNode }) {
  return <span className="ml-auto min-w-0 truncate text-right text-[12.5px] text-dim">{children}</span>;
}

/** The row under a panel head that holds its search and its filters. */
export function Toolbar({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <div className={`flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-2.5 ${className}`}>{children}</div>;
}

/** A line saying a panel has nothing to show. */
export function Blank({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <p className={`m-0 px-3.5 py-3 text-[13.5px] leading-[1.5] text-dim ${className}`}>{children}</p>;
}

/** Filter chips that are links: the one applied is ink. */
export function Picks({ label, children, className = "" }: { label: string; children: ReactNode; className?: string }) {
  return (
    <nav aria-label={label} className={`flex flex-wrap items-center gap-[5px] ${className}`}>
      {children}
    </nav>
  );
}

export function PickLink({ href, on, children }: { href: string; on: boolean; children: ReactNode }) {
  return (
    <Link href={href} aria-current={on ? "true" : undefined} className={`flex h-6 flex-none items-center rounded-[5px] border-[1.5px] border-ink px-[7px] text-[12px] font-semibold leading-none no-underline ${on ? "bg-ink text-paper hover:text-paper" : "bg-paper text-ink hover:bg-ground"}`}>
      {children}
    </Link>
  );
}

export type GridHead = string | { label: string; num?: boolean; hidden?: boolean };

/**
 * A dense table as grid rows: pixel heads, dashed rows, one template shared
 * by the head and every row. Under `minWidth` it scrolls sideways inside its
 * panel. `ruled` draws the dashed rule above the heads, after a toolbar.
 */
export function Grid({ cols, header, children, minWidth = 760, label, ruled, className = "" }: { cols: string; header: GridHead[]; children: ReactNode; minWidth?: number; label?: string; ruled?: boolean; className?: string }) {
  return (
    <div className={`overflow-x-auto ${className}`}>
      <div role="table" aria-label={label} style={{ minWidth }}>
        <div role="row" className={`thead grid h-[30px] items-center gap-x-3.5 whitespace-nowrap px-3.5 pb-0 ${ruled ? "px-rule" : ""}`} style={{ gridTemplateColumns: cols }}>
          {header.map((h, i) => {
            const head = typeof h === "string" ? { label: h } : h;
            return (
              <span key={i} role="columnheader" className={`min-w-0 truncate ${head.num ? "text-right" : ""}`}>
                {head.hidden ? <span className="sr-only">{head.label}</span> : head.label}
              </span>
            );
          })}
        </div>
        <div role="rowgroup" className="rows border-b-0">
          {children}
        </div>
      </div>
    </div>
  );
}

/** A row of a Grid: 38 px, taller only when a cell holds two lines. */
export function Row({ cols, children, className = "", title, style }: { cols: string; children: ReactNode; className?: string; title?: string; style?: CSSProperties }) {
  return (
    <div role="row" title={title} className={`grid min-h-[38px] items-center gap-x-3.5 px-3.5 py-1 text-[13.5px] leading-[1.35] text-ink ${className}`} style={{ gridTemplateColumns: cols, ...style }}>
      {children}
    </div>
  );
}

/** Cuts a line with an ellipsis, leaving room inside for the focus ring of a link it holds. */
export const CUT = "-m-1 truncate p-1";

/** In a clipped flex cell: the name keeps its room and is cut last; what follows it is cut first. */
export const LEAD = "max-w-full flex-none truncate";

/** A cell of a Row. `num` is a right-aligned figure, `mono` an identifier, `clip` cuts what does not fit. */
export function Cell({ children, className = "", num, mono, clip, title }: { children?: ReactNode; className?: string; num?: boolean; mono?: boolean; clip?: boolean; title?: string }) {
  return (
    <div role="cell" title={title} className={`min-w-0 ${clip ? CUT : ""} ${num ? "text-right tabular-nums" : ""} ${mono ? "font-mono text-[12.5px]" : ""} ${className}`}>
      {children}
    </div>
  );
}

const LINKS = { lead: "font-semibold text-ink", quiet: "text-text", mono: "font-mono text-[12.5px] text-ink", faint: "font-mono text-[12.5px] text-dim" };

/** A link in a row to the record it names: the row's name, a quieter mention, or an identifier. */
export function RowLink({ href, children, className = "", look = "lead" }: { href: string; children: ReactNode; className?: string; look?: keyof typeof LINKS }) {
  return (
    <Link href={href} className={`no-underline hover:text-accent ${LINKS[look]} ${className}`}>
      {children}
    </Link>
  );
}

/** A list of lines separated by dashed rules: facts of a record, short logs. */
export function Lines({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <ul className={`rows m-0 list-none border-b-0 p-0 ${className}`}>{children}</ul>;
}

/** One line: what it is on the left, its value on the right, then its chips and buttons, which wrap under it on a phone; `below` adds a second, muted line. */
export function Line({ children, right, actions, below, title, className = "" }: { children: ReactNode; right?: ReactNode; actions?: ReactNode; below?: ReactNode; title?: string; className?: string }) {
  return (
    <li title={title} className={`min-h-[36px] px-3.5 py-[7px] text-[13px] leading-[1.4] text-ink ${className}`}>
      <div className="flex min-h-[22px] flex-wrap items-center gap-x-3 gap-y-1">
        <span className={`min-w-0 flex-1 basis-[120px] ${CUT}`}>{children}</span>
        {right !== undefined && right !== null && right !== false && <span className={`max-w-[62%] flex-none text-right font-mono text-[12px] text-dim ${CUT}`}>{right}</span>}
        {actions && <span className="ml-auto flex flex-none items-center gap-1.5">{actions}</span>}
      </div>
      {below && <div className="mt-0.5 truncate font-mono text-[12px] text-dim">{below}</div>}
    </li>
  );
}

/**
 * Figures side by side in one panel, separated by ink rules; they wrap on
 * narrow screens. Each cell rules its four sides (the right and the bottom
 * as a shadow, so two cells share one line) and the panel clips the rules
 * that fall on its edge.
 */
export function Stats({ children, min = 160, className = "" }: { children: ReactNode; min?: number; className?: string }) {
  return (
    <Panel size="sm" className={className}>
      <div className="-ml-[1.5px] -mt-[1.5px] grid" style={{ gridTemplateColumns: `repeat(auto-fit, minmax(min(100%, ${min}px), 1fr))` }}>
        {children}
      </div>
    </Panel>
  );
}

const CELL_RULES = { boxShadow: "1.5px 0 0 var(--ink), 0 1.5px 0 var(--ink), 1.5px 1.5px 0 var(--ink)" };

/** One cell of Stats: a label in the pixel voice over whatever it measures. */
export function StatCell({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 border-l-[1.5px] border-t-[1.5px] border-ink px-3.5 pb-2.5 pt-2" style={CELL_RULES}>
      <div className="eyebrow truncate">{label}</div>
      {children}
    </div>
  );
}

/** One figure: its label, the number in pixel digits, a line of detail. */
export function Stat({ label, value, sub, tone }: { label: string; value: string | number; sub?: ReactNode; tone?: "bad" | "warn" }) {
  return (
    <StatCell label={label}>
      <div className={`px-num mt-1 text-[26px] leading-[28px] [overflow-wrap:anywhere] ${tone === "bad" ? "text-bad" : tone === "warn" ? "text-warn" : ""}`}>{value}</div>
      {sub && <div className="mt-1 font-mono text-[12px] leading-[1.4] text-dim">{sub}</div>}
    </StatCell>
  );
}

// A full bar is 8 blocks: 5 px each, 1 px apart.
const SPARK_BLOCKS = 8;
const SPARK_STEP = 6;

/** A daily series as stepped pixel bars, the last day in blue. */
export function Spark({ points, label }: { points: { day: string; count: number }[]; label: string }) {
  const max = Math.max(1, ...points.map((p) => p.count));
  const total = points.reduce((n, p) => n + p.count, 0);
  return (
    <div role="img" aria-label={`${label}: ${total.toLocaleString("en-US")} in ${points.length} days, at most ${max.toLocaleString("en-US")} in a day`} className="flex items-end justify-end gap-0.5 border-b-[1.5px] border-dashed border-ink" style={{ height: SPARK_BLOCKS * SPARK_STEP + 2 }}>
      {points.map((p, i) => {
        const blocks = p.count <= 0 ? 0 : Math.max(1, Math.round((p.count / max) * SPARK_BLOCKS));
        return (
          <span key={p.day} title={`${p.day}: ${p.count}`} className={`flex h-full min-w-[3px] max-w-[14px] flex-1 items-end pb-0.5 ${i === points.length - 1 ? "text-accent" : "text-ink"}`}>
            {blocks > 0 && <span className="block w-full" style={{ height: blocks * SPARK_STEP - 1, backgroundImage: "repeating-linear-gradient(to top, currentColor 0 5px, transparent 5px 6px)" }} />}
          </span>
        );
      })}
    </div>
  );
}

/** The foot of a keyset-paged list: the way to the next page, and whatever else the page offers there. */
export function Foot({ next, nextLabel = "Next page", children }: { next?: string | null; nextLabel?: string; children?: ReactNode }) {
  if (!next && !children) return null;
  return (
    <div className="flex min-h-8 flex-wrap items-center gap-x-4 gap-y-2 border-t-[1.5px] border-ink bg-ground px-3.5 py-2">
      {next && (
        <LinkButton href={next} variant="outline" size="sm" arrow>
          {nextLabel}
        </LinkButton>
      )}
      {children}
    </div>
  );
}

/** An address that leaves the console (Stripe, GitHub, an invoice). */
export function Out({ href, children, className = "" }: { href: string; children: ReactNode; className?: string }) {
  return (
    <a href={href} target="_blank" rel="noreferrer" className={`px-link ${className}`}>
      {children}
    </a>
  );
}
