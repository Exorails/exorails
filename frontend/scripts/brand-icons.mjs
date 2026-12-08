#!/usr/bin/env node
// Downloads the brand icons (Simple Icons, CC0) that the console's tool
// badges and the site's logo strip use into public/brands/<slug>.svg, and
// writes src/lib/brand-icons.ts, the list the components check before
// asking for one. The icons ship with the app: the CDN answers browsers but
// turns away servers (the image optimizer of the production host got 403s),
// and visitors' browsers never ask it. Run it after adding an icon slug to
// the catalogue or the logo strip, then commit what it wrote:
//
//   node scripts/brand-icons.mjs [extra-slug …]

import { mkdir, writeFile } from "node:fs/promises";

// The catalogue's slugs (catalog_entries.icon) and the site's logo strip.
const SLUGS = [
  "airtable", "amazons3", "asana", "box", "clickhouse", "clickup", "cloudflare", "databricks", "dropbox", "elasticsearch",
  "figma", "github", "gmail", "googlebigquery", "googlecalendar", "googledrive", "googlesheets", "graphql", "hubspot",
  "huggingface", "intercom", "jira", "kubernetes", "linear", "microsoftsqlserver", "miro", "mixpanel", "mongodb", "mysql",
  "netlify", "notion", "openapiinitiative", "openssh", "postgresql", "posthog", "prometheus", "redis", "salesforce",
  "semrush", "sentry", "slack", "snowflake", "stripe", "supabase", "vercel", "zapier", "zendesk",
  "facebook", "instagram", "meta", "x", "linkedin",
  ...process.argv.slice(2),
];

// Icons Simple Icons dropped at the brand's request, taken from the last
// release that had them (same CC0 path data, coloured like the others).
const PINNED = { linkedin: "https://cdn.jsdelivr.net/npm/simple-icons@9.21.0/icons/linkedin.svg" };

const COLOR = "15161a";
// What a plain icon file may contain: one <svg> of paths, nothing that runs
// or loads (they are served from our own origin).
const UNSAFE = /<script|<foreignObject|\son[a-z]+\s*=|href\s*=|javascript:|<iframe|<object|<embed/i;

await mkdir("public/brands", { recursive: true });
const ok = [];
const missing = [];
for (const slug of [...new Set(SLUGS)].sort()) {
  if (!/^[a-z0-9]+$/.test(slug)) throw new Error(`not a Simple Icons slug: ${slug}`);
  const res = await fetch(PINNED[slug] ?? `https://cdn.simpleicons.org/${slug}/${COLOR}`, {
    headers: { "User-Agent": "Mozilla/5.0 (X11; Linux x86_64) exorails-brand-icons/1", Accept: "image/svg+xml" },
  });
  let body = res.ok ? await res.text() : "";
  if (PINNED[slug] && !/\sfill=/.test(body)) body = body.replace("<svg ", `<svg fill="#${COLOR}" `);
  if (!res.ok || !body.trimStart().startsWith("<svg") || UNSAFE.test(body) || body.length > 32_000) {
    missing.push(`${slug} (${res.status})`);
    continue;
  }
  await writeFile(`public/brands/${slug}.svg`, body.trim() + "\n");
  ok.push(slug);
}
await writeFile(
  "src/lib/brand-icons.ts",
  `// Written by scripts/brand-icons.mjs: the brand icons in public/brands/.\n` +
    `export const BRAND_ICONS: ReadonlySet<string> = new Set([\n${ok.map((s) => `  "${s}",`).join("\n")}\n]);\n\n` +
    `/** The same-origin address of a brand icon, or null when it is not shipped. */\n` +
    `export function brandIcon(slug: string | null | undefined): string | null {\n  return slug && BRAND_ICONS.has(slug) ? \`/brands/\${slug}.svg\` : null;\n}\n`,
);
console.log(`${ok.length} icons in public/brands/`);
if (missing.length) console.log(`not available: ${missing.join(", ")}`);
