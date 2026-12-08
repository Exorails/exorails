import { useTranslations } from "next-intl";
import Link from "next/link";
import type { AnchorHTMLAttributes, ButtonHTMLAttributes, CSSProperties, HTMLAttributes, InputHTMLAttributes, ReactNode, SelectHTMLAttributes, TextareaHTMLAttributes } from "react";
import { Pix } from "./pix";

// The pixel rail primitives. Their looks are the px-* classes of globals.css;
// design/pixel-rail/IMPLEMENTATION.md lists them all.

type Variant = "ink" | "outline" | "link" | "accent";
type Size = "sm" | "md" | "lg";

const variants: Record<Variant, string> = {
  ink: "px-btn px-btn-ink",
  accent: "px-btn px-btn-accent",
  outline: "px-btn px-btn-paper",
  link: "px-link inline-flex items-center gap-[7px] border-0 bg-transparent p-0",
};
const sizes: Record<Size, string> = { sm: "px-btn-sm", md: "", lg: "px-btn-lg" };
const linkSizes: Record<Size, string> = { sm: "text-[12.5px]", md: "text-[13px]", lg: "text-[17px]" };

function buttonClass(variant: Variant, size: Size, className: string) {
  return `${variants[variant]} ${variant === "link" ? linkSizes[size] : sizes[size]} ${className}`;
}

type ButtonLook = {
  variant?: Variant;
  /** md is the console button (32 px), sm sits in a row (24 px), lg is the site's call to action. */
  size?: Size;
  /** Ends the label with the pixel arrow, which nudges on hover. */
  arrow?: boolean;
};

export function Button({ variant = "ink", size = "md", arrow, className = "", children, ...props }: ButtonHTMLAttributes<HTMLButtonElement> & ButtonLook) {
  return (
    <button type={props.type ?? "button"} className={buttonClass(variant, size, className)} {...props}>
      {children}
      {arrow && <Pix name="arrow" className="px-arrow" />}
    </button>
  );
}

export function LinkButton({
  href,
  variant = "ink",
  size = "md",
  arrow,
  className = "",
  children,
  external,
  ...props
}: Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "href"> & ButtonLook & { href: string; external?: boolean }) {
  const cls = buttonClass(variant, size, className);
  const body = (
    <>
      {children}
      {arrow && <Pix name="arrow" className="px-arrow" />}
    </>
  );
  if (external || href.startsWith("http")) {
    return (
      <a href={href} className={cls} {...props}>
        {body}
      </a>
    );
  }
  return (
    <Link href={href} className={cls} {...props}>
      {body}
    </Link>
  );
}

export function Input({ className = "", mono, ...props }: InputHTMLAttributes<HTMLInputElement> & { mono?: boolean }) {
  return <input className={`px-field ${mono ? "font-mono text-[13px]" : ""} ${className}`} {...props} />;
}

export function Textarea({ className = "", ...props }: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea className={`px-field min-h-28 ${className}`} {...props} />;
}

export function Select({ className = "", ...props }: SelectHTMLAttributes<HTMLSelectElement>) {
  return <select className={`px-field ${className}`} {...props} />;
}

export function Field({ label, hint, error, children, className = "", htmlFor }: { label?: string; hint?: string; error?: string | null; children: ReactNode; className?: string; htmlFor?: string }) {
  return (
    <div className={className}>
      {label && (
        <label htmlFor={htmlFor} className="mb-1.5 block text-[13px] font-semibold text-ink">
          {label}
        </label>
      )}
      {children}
      {hint && !error && <div className="mt-1.5 text-[12.5px] leading-[1.45] text-dim">{hint}</div>}
      {error && (
        <div className="mt-1.5 flex items-baseline gap-1.5 text-[12.5px] font-medium leading-[1.45] text-bad">
          <span className="px-lamp px-lamp-bad" aria-hidden="true" />
          <span className="min-w-0">{error}</span>
        </div>
      )}
    </div>
  );
}

/** A small label in the pixel voice, muted; `accent` turns it blue. */
export function Eyebrow({ children, className = "", accent }: { children: ReactNode; className?: string; accent?: boolean }) {
  return <div className={`eyebrow ${accent ? "!text-accent" : ""} ${className}`}>{children}</div>;
}

export function Headline({ children, className = "", as: Tag = "h1", size = "36px" }: { children: ReactNode; className?: string; as?: "h1" | "h2" | "h3"; size?: string }) {
  return (
    <Tag className={`headline m-0 ${className}`} style={{ fontSize: size }}>
      {children}
    </Tag>
  );
}

/** The tag above a heading: the pixel voice in blue, led by a blinking square. */
export function PixTag({ children, dot = true, className = "", as: Tag = "div" }: { children: ReactNode; dot?: boolean; className?: string; as?: "div" | "span" | "p" }) {
  return (
    <Tag className={`px-tag ${className}`}>
      {dot && <span className="px-tag-dot" aria-hidden="true" />}
      {children}
    </Tag>
  );
}

type ChipTone = "ink" | "blue" | "good" | "warn" | "bad";

/** A small outlined label. The good, warn and bad tones lead with a status lamp, which blinks when `live`. */
export function Chip({ children, tone = "ink", live, className = "" }: { children: ReactNode; tone?: ChipTone; live?: boolean; className?: string }) {
  return <span className={`px-chip ${tone === "ink" ? "" : `px-chip-${tone}`} ${live ? "px-live" : ""} ${className}`}>{children}</span>;
}

export function Tag({ children }: { children: ReactNode }) {
  return <Chip>{children}</Chip>;
}

type LampTone = "ink" | "good" | "warn" | "bad" | "busy" | "off";

/** A 7 px square status light. Decoration unless it is given a label. */
export function Lamp({ tone = "ink", live, label, className = "" }: { tone?: LampTone; live?: boolean; label?: string; className?: string }) {
  return <span className={`px-lamp ${tone === "ink" ? "" : `px-lamp-${tone}`} ${live ? "px-live" : ""} ${className}`} role={label ? "img" : undefined} aria-label={label} aria-hidden={label ? undefined : true} />;
}

/** A source's health, as a lamp and a word: ok, needs authorization, unreachable, not probed. */
export function StatusDot({ status }: { status: string }) {
  const t = useTranslations("common.status");
  const tone: LampTone = status === "ok" ? "good" : status === "needs_auth" ? "warn" : status === "unreachable" ? "bad" : "off";
  const text = status === "ok" ? t("ok") : status === "needs_auth" ? t("needsAuth") : status === "unreachable" ? t("unreachable") : t("unknown");
  return (
    <span className="inline-flex items-center gap-2 text-[13px] text-text">
      <Lamp tone={tone} />
      {text}
    </span>
  );
}

/** A stored secret: eight squares, never its value nor its length. */
export function Secret({ label, className = "" }: { label?: string; className?: string }) {
  const t = useTranslations("common");
  return <span className={`px-secret ${className}`} role="img" aria-label={label ?? t("secret")} />;
}

export function Empty({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <p className={`m-0 mt-7 rounded-[10px] border-[1.5px] border-dashed border-dim px-4 py-3.5 text-[14px] text-dim ${className}`}>{children}</p>;
}

/** The ink terminal block, dark on every theme. */
export function Pre({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <pre className={`px-term m-0 whitespace-pre-wrap break-all px-[18px] py-4 ${className}`}>{children}</pre>;
}

/**
 * A panel: paper, ink outline, rounded, clipped to its outline. `size="sm"`
 * is the console's (radius 10); `lift` gives it the hard pixel shadow, in
 * ink or in blue. One lifted panel per screen at most.
 */
export function Panel({ children, className = "", size = "md", lift, ...props }: HTMLAttributes<HTMLDivElement> & { size?: "md" | "sm"; lift?: boolean | "blue" }) {
  const shadow = lift ? `${lift === "blue" ? "px-lift-blue" : "px-lift"} ${size === "sm" ? "px-lift-sm" : ""}` : "";
  return (
    <div className={`${size === "sm" ? "px-panel-sm" : "px-panel"} ${shadow} ${className}`} {...props}>
      {children}
    </div>
  );
}

/** The ground bar at the top of a panel: its title in the pixel voice, an optional count, an optional action on the right. */
export function PanelHead({ title, count, action, children, className = "", as: Tag = "h2" }: { title: ReactNode; count?: ReactNode; action?: ReactNode; children?: ReactNode; className?: string; as?: "h2" | "h3" | "h4" | "div" }) {
  return (
    <div className={`px-panel-head ${className}`}>
      <Tag className="px-panel-title">{title}</Tag>
      {count !== undefined && count !== null && <span className="px-count">{count}</span>}
      {children}
      {action && <div className="ml-auto flex flex-none items-center gap-2.5">{action}</div>}
    </div>
  );
}

/** The link of a panel head ("Manage", "All calls"), ending with the pixel arrow. */
export function PanelLink({ href, children, className = "" }: { href: string; children: ReactNode; className?: string }) {
  return (
    <Link href={href} className={`px-panel-action ${className}`}>
      {children}
      <Pix name="arrow" />
    </Link>
  );
}

export function Card({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <div className={`px-panel p-6 ${className}`}>{children}</div>;
}

export function Divider() {
  return <div className="px-rule my-2.5" />;
}

type MeterTone = "accent" | "ink" | "warn" | "bad";

/**
 * A meter of n slots filled to pct: a `progressbar` named by `label`, or
 * decoration when the number is written next to it. It reads full only at
 * 100 %, and anything above zero lights one slot. `live` blinks the last
 * lit slot.
 */
export function Meter({ pct, slots = 10, tone = "accent", live, label, valueText, decorative, className = "" }: { pct: number; slots?: number; tone?: MeterTone; live?: boolean; label?: string; valueText?: string; decorative?: boolean; className?: string }) {
  const p = Math.min(100, Math.max(0, Number.isFinite(pct) ? pct : 0));
  const lit = p <= 0 ? 0 : p >= 100 ? slots : Math.min(slots - 1, Math.max(1, Math.round((p / 100) * slots)));
  const a11y: HTMLAttributes<HTMLDivElement> = decorative ? { "aria-hidden": true } : { role: "progressbar", "aria-valuemin": 0, "aria-valuemax": 100, "aria-valuenow": Math.round(p), "aria-label": label, "aria-valuetext": valueText };
  return (
    <div className={`px-meter ${tone === "accent" ? "" : `px-meter-${tone}`} ${className}`} {...a11y}>
      {Array.from({ length: slots }, (_, i) => (
        <span key={i} data-on={i < lit ? "" : undefined} className={live && i === lit - 1 ? "px-live" : undefined} />
      ))}
    </div>
  );
}

/** A meter with its label and its value above it. */
export function Bar({ label, value, pct, tone = "ink", slots = 10 }: { label: ReactNode; value: ReactNode; pct: number; tone?: "ink" | "accent"; slots?: number }) {
  return (
    <div>
      <div className="mb-2 flex items-baseline justify-between gap-4 text-[13px] text-text">
        <span className="min-w-0">{label}</span>
        <span className="text-right font-mono text-[12.5px]">{value}</span>
      </div>
      <Meter pct={pct} slots={slots} tone={tone} label={typeof label === "string" ? label : undefined} valueText={typeof value === "string" ? value : undefined} />
    </div>
  );
}

/**
 * The rail: a dashed blue line that marches. The site's (12 px high) carries
 * an ink packet; the console's (`size="sm"`) carries one only when asked,
 * because there a packet means something really travels.
 */
export function Rail({ vertical, size = "md", packet, back, speed, className = "" }: { vertical?: boolean; size?: "md" | "sm"; packet?: boolean; back?: boolean; speed?: number; className?: string }) {
  const cls = [vertical ? "px-rail-y" : size === "sm" ? "" : "px-rail", size === "sm" ? "px-rail-sm" : "", packet === undefined ? "" : packet ? "px-rail-packet" : "px-rail-quiet", back ? "px-rail-back" : "", className].filter(Boolean).join(" ");
  return <div className={cls} style={speed ? ({ "--px-rail-speed": `${speed}s` } as CSSProperties) : undefined} aria-hidden="true" />;
}

const kpiSizes = { sm: "text-[22px] leading-[24px]", md: "text-[30px] leading-[34px]", lg: "text-[46px] leading-[1.05]" };

/** A big number in pixel digits over its label; `unit` follows the number, `icon` leads the label. */
export function Kpi({ value, label, unit, icon, size = "md", className = "" }: { value: ReactNode; label: ReactNode; unit?: ReactNode; icon?: ReactNode; size?: "sm" | "md" | "lg"; className?: string }) {
  return (
    <div className={className}>
      <div className={`px-num flex items-baseline gap-1.5 ${kpiSizes[size]}`}>
        <span>{value}</span>
        {unit && <span className="text-[16px] text-dim">{unit}</span>}
      </div>
      <div className="mt-1 flex items-center gap-[7px] text-[13px] leading-[18px] text-dim">
        {icon}
        {label}
      </div>
    </div>
  );
}

export type TabItem = { href: string; label: ReactNode; current?: boolean; minor?: boolean };

/**
 * A tab bar of links, the current one marked with aria-current. The `minor`
 * tabs sit after the others, smaller, at the right. The caller says which
 * tab is current, so this renders on the server.
 */
export function Tabs({ items, label, className = "" }: { items: TabItem[]; label: string; className?: string }) {
  const tab = (it: TabItem) => (
    <Link key={it.href} href={it.href} className={`px-tab ${it.minor ? "px-tab-minor" : ""}`} aria-current={it.current ? "page" : undefined}>
      {it.label}
    </Link>
  );
  const minor = items.filter((it) => it.minor);
  return (
    <nav aria-label={label} className={`px-tabs ${className}`}>
      {items.filter((it) => !it.minor).map(tab)}
      {minor.length > 0 && <span className="px-tabs-gap" aria-hidden="true" />}
      {minor.map(tab)}
    </nav>
  );
}

const tag = (locale?: string) => (locale === "fr" ? "fr-FR" : "en-GB");

/** Formats an ISO date as "2 Jun 2026", or "2 juin 2026" in French. */
export function fmtDate(iso?: string | null, locale?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  return d.toLocaleDateString(tag(locale), { day: "numeric", month: "short", year: "numeric" });
}

/** Relative time: "2 min ago", "yesterday"; in French "il y a 2 min", "hier". */
export function ago(iso?: string | null, locale?: string): string {
  const fr = locale === "fr";
  if (!iso) return fr ? "jamais" : "never";
  const diff = Date.now() - new Date(iso).getTime();
  const m = Math.round(diff / 60000);
  if (m < 1) return fr ? "à l’instant" : "just now";
  if (m < 60) return fr ? `il y a ${m} min` : `${m} min ago`;
  const h = Math.round(m / 60);
  if (h < 24) return fr ? `il y a ${h} h` : `${h} h ago`;
  const d = Math.round(h / 24);
  if (d === 1) return fr ? "hier" : "yesterday";
  if (d < 30) return fr ? `il y a ${d} j` : `${d} d ago`;
  return fmtDate(iso, locale);
}

/**
 * Relative time ahead: "in 4 minutes", in French "dans 4 minutes". A time
 * already passed reads as a minute away: the thing is due now.
 */
export function until(iso?: string | null, locale?: string): string {
  if (!iso) return "";
  const rtf = new Intl.RelativeTimeFormat(tag(locale), { numeric: "always" });
  const m = Math.max(1, Math.round((new Date(iso).getTime() - Date.now()) / 60000));
  if (m < 60) return rtf.format(m, "minute");
  const h = Math.round(m / 60);
  if (h < 24) return rtf.format(h, "hour");
  return rtf.format(Math.round(h / 24), "day");
}

export function fmtNum(n: number | string | null | undefined, locale?: string): string {
  if (n === null || n === undefined) return "0";
  return Number(n).toLocaleString(locale === "fr" ? "fr-FR" : "en-US");
}

export function money(cents: number): string {
  return "$" + (cents / 100).toLocaleString("en-US", { minimumFractionDigits: cents % 100 === 0 ? 0 : 2, maximumFractionDigits: 2 });
}
