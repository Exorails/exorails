/** Formatting helpers safe to call from Server and Client Components. */

/** First characters of an id, for dense admin tables. */
export function short(id: string | null | undefined): string {
  return id ? id.slice(0, 8) : "—";
}

/** Compact GitHub star count: 842, 1.2k, 12k, 1.1M. */
export function fmtStars(n: number): string {
  if (n < 1000) return String(n);
  if (n < 10000) return (n / 1000).toFixed(1).replace(/\.0$/, "") + "k";
  if (n < 1000000) return Math.round(n / 1000) + "k";
  return (n / 1000000).toFixed(1).replace(/\.0$/, "") + "M";
}
