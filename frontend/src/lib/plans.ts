/**
 * The gateway plans, as GET /v1/plans serves them from plan_definitions
 * (admin-editable). Prices are never written in the frontend: a page that
 * cannot reach the API shows the plans without their prices.
 */
export type Plan = {
  code: string;
  name: string;
  tagline: string;
  baseCentsMonthly: number;
  baseCentsYearly: number;
  includedCalls: number;
  blockSize: number;
  blockCents: number;
  /** Seats included in the base price (Team: 5). */
  includedSeats: number;
  /** The price of one seat beyond the included ones, per month, in cents. */
  extraSeatCents: number;
  maxEnvs: number | null;
  maxToolsPerEnv: number | null;
  maxSkillsPerEnv?: number | null;
  callLogRetentionHours: number;
  auditRetentionDays: number;
  browserAddonCents?: number;
  browserMinutesMonthly?: number;
  browserMaxConcurrent?: number;
  features: Record<string, boolean>;
  sort: number;
  public?: boolean;
};

/**
 * What the API answers on /v1/plans. Amounts are the same number in every
 * currency it lists (6 USD or 6 EUR); `currency` is the default one and
 * `currencies`, when present, the ones checkout accepts.
 */
export type PlansResponse = { plans: Plan[]; currency?: string; currencies?: string[] };

export const CURRENCIES = ["usd", "eur"] as const;
export type Currency = (typeof CURRENCIES)[number];
export const DEFAULT_CURRENCY: Currency = "usd";

export function isCurrency(v: unknown): v is Currency {
  return v === "usd" || v === "eur";
}

/** The currencies the API offers, in a stable order, never empty. */
export function currenciesOf(res: PlansResponse | null | undefined): Currency[] {
  const listed = (res?.currencies ?? []).map((c) => c.toLowerCase()).filter(isCurrency);
  return listed.length ? CURRENCIES.filter((c) => listed.includes(c)) : [...CURRENCIES];
}

/**
 * The currency a visitor sees first: euros in French, dollars in English,
 * when the API offers it; else the API's default. The toggle changes it.
 */
export function currencyOf(res: PlansResponse | null | undefined, locale?: string): Currency {
  const byLocale: Currency = locale === "fr" ? "eur" : "usd";
  if (locale && currenciesOf(res).includes(byLocale)) return byLocale;
  const c = res?.currency?.toLowerCase();
  return isCurrency(c) ? c : DEFAULT_CURRENCY;
}

/**
 * The shape of the grid while the API does not answer: codes, names and
 * the limits the legal pages quote (retention), never a price. Every
 * amount here is 0 and `priced` says so: a price shown from these would be
 * invented.
 */
export const fallbackPlans: Plan[] = [
  { code: "free", name: "Free", tagline: "", baseCentsMonthly: 0, baseCentsYearly: 0, includedCalls: 0, blockSize: 0, blockCents: 0, includedSeats: 1, extraSeatCents: 0, maxEnvs: null, maxToolsPerEnv: null, callLogRetentionHours: 24, auditRetentionDays: 0, features: {}, sort: 0 },
  { code: "pro", name: "Pro", tagline: "", baseCentsMonthly: 0, baseCentsYearly: 0, includedCalls: 0, blockSize: 0, blockCents: 0, includedSeats: 1, extraSeatCents: 0, maxEnvs: null, maxToolsPerEnv: null, callLogRetentionHours: 720, auditRetentionDays: 0, features: {}, sort: 1 },
  { code: "team", name: "Team", tagline: "", baseCentsMonthly: 0, baseCentsYearly: 0, includedCalls: 0, blockSize: 0, blockCents: 0, includedSeats: 0, extraSeatCents: 0, maxEnvs: null, maxToolsPerEnv: null, callLogRetentionHours: 2160, auditRetentionDays: 90, features: {}, sort: 2 },
  { code: "enterprise", name: "Enterprise", tagline: "", baseCentsMonthly: 0, baseCentsYearly: 0, includedCalls: 0, blockSize: 0, blockCents: 0, includedSeats: 0, extraSeatCents: 0, maxEnvs: null, maxToolsPerEnv: null, callLogRetentionHours: 8760, auditRetentionDays: 365, features: {}, sort: 3 },
];

/** The plans to render: the API's when it answered, else the fallback shape (unpriced). */
export function plansOf(res: PlansResponse | null | undefined): { plans: Plan[]; priced: boolean } {
  return res?.plans?.length ? { plans: [...res.plans].sort((a, b) => a.sort - b.sort), priced: true } : { plans: fallbackPlans, priced: false };
}

export function fmtCalls(n: number, locale = "en"): string {
  return n.toLocaleString(locale === "fr" ? "fr-FR" : "en-US");
}

export function shortCalls(n: number): string {
  if (n >= 1e6) return Math.round(n / 1e5) / 10 + "M";
  if (n >= 1e3) return Math.round(n / 1e3) + "k";
  return String(n);
}

/** Formats cents in a currency: $6, 6 €, $4.50, 4,50 €. */
export function money(cents: number, currency: string = DEFAULT_CURRENCY, locale = "en"): string {
  const v = cents / 100;
  const whole = Number.isInteger(v);
  const tag = locale === "fr" ? "fr-FR" : "en-US";
  const num = v.toLocaleString(tag, { minimumFractionDigits: whole ? 0 : 2, maximumFractionDigits: 2 });
  switch (currency.toLowerCase()) {
    case "eur":
      return locale === "fr" ? `${num} €` : `€${num}`;
    case "usd":
      return locale === "fr" ? `${num} $` : `$${num}`;
    case "gbp":
      return `£${num}`;
  }
  return `${num} ${currency.toUpperCase()}`;
}

/** A plan's monthly base, on the monthly or the yearly rhythm (the yearly price spread over twelve months). */
export function baseMonthly(p: Plan, annual: boolean): number {
  return annual && p.baseCentsYearly > 0 ? Math.round(p.baseCentsYearly / 12) : p.baseCentsMonthly;
}

export function byCode(plans: Plan[], code: string): Plan {
  return plans.find((p) => p.code === code) ?? fallbackPlans.find((p) => p.code === code) ?? fallbackPlans[0];
}
