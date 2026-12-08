"use client";

import Image from "next/image";
import { useState } from "react";
import { Lamp } from "@/components/ui/primitives";
import { brandIcon } from "@/lib/brand-icons";
import { API_URL } from "@/lib/config";
import type { Call, CatalogEntry, Tool } from "@/lib/types";

// Catalogue ids and Simple Icons slugs differ for these connectors.
const connectorIcons: Record<string, string> = {
  gcal: "googlecalendar",
  gsheets: "googlesheets",
  gdrive: "googledrive",
  bigquery: "googlebigquery",
  postgres: "postgresql",
  mssql: "microsoftsqlserver",
  ssh: "openssh",
  s3: "amazons3",
  "http-api": "openapiinitiative",
  "databricks-genie": "databricks",
  atlassian: "jira",
  linkedin_ads: "linkedin",
  meta_ads: "meta",
  x_ads: "x",
};

/**
 * The logo plate: a two-letter mono badge, replaced by the stored catalogue
 * logo when there is one (logoId = catalogue entry id), else by the brand
 * icon when we ship it. The brand icons are files of the app (public/brands/,
 * written by scripts/brand-icons.mjs), so a signed-in browser never tells an
 * icon CDN its address or which systems the company uses.
 */
export function ToolIcon({ mono, icon, logoId, src, size = 32 }: { mono: string; icon: string | null; logoId?: string | null; src?: string | null; size?: number }) {
  const [failed, setFailed] = useState<{ logo?: string; brand?: string }>({});
  // The plate's outline takes 1.5 px a side; a brand icon sits at 15 px in a 26 px plate.
  const box = size - 3;
  const inner = Math.round(size * 0.58);
  const logoURL = src ? `${API_URL}${src}` : logoId ? `${API_URL}/v1/catalog/${encodeURIComponent(logoId)}/logo` : null;
  const logo = logoURL !== failed.logo ? logoURL : null;
  const iconSlug = icon ? connectorIcons[icon] ?? icon : null;
  const brandURL = brandIcon(iconSlug);
  // Remember failures independently: a missing brand must not retry a missing
  // catalogue logo forever. Comparing URLs also allows a changed prop to load.
  const brand = !logo && brandURL !== failed.brand ? brandURL : null;
  return (
    <span className="px-plate relative overflow-hidden font-mono text-[11px] font-medium leading-none text-ink" style={{ width: size, height: size, borderRadius: size < 24 ? 5 : 6 }}>
      <span>{mono}</span>
      {logo && (
        // Next Image replays load errors that occurred before hydration.
        <Image unoptimized src={logo} alt="" width={box} height={box} className="absolute inset-0 m-auto bg-white object-contain" style={{ width: box, height: box, padding: Math.max(2, Math.round(size * 0.12)) }} onError={() => setFailed((previous) => ({ ...previous, logo }))} />
      )}
      {brand && <Image unoptimized src={brand} alt="" width={inner} height={inner} className="absolute inset-0 m-auto bg-white" style={{ width: inner, height: inner }} onError={() => setFailed((previous) => ({ ...previous, brand }))} />}
    </span>
  );
}

/** Icon inputs for a tool: from its catalogue entry when known. */
export function monoOf(t: { alias: string; label: string; catalogId?: string | null }, catalog?: CatalogEntry[]): { mono: string; icon: string | null; logoId: string | null } {
  const c = catalog?.find((x) => x.id === t.catalogId);
  if (c) return { mono: c.mono, icon: c.icon, logoId: c.hasLogo ? c.id : null };
  const src = t.label || t.alias;
  // Without the catalogue, try the stored logo, then a known brand or the badge.
  return { mono: src.slice(0, 2), icon: t.catalogId ? connectorIcons[t.catalogId] ?? null : null, logoId: t.catalogId ?? null };
}

/** What a row needs to draw a tool's plate. */
export type ToolRef = Pick<Tool, "id" | "alias" | "label" | "catalogId">;

/** A tool's plate, from the tool alone (no catalogue at hand). */
export function ToolPlate({ tool, size = 26 }: { tool: ToolRef; size?: number }) {
  const { mono, icon, logoId } = monoOf(tool);
  return <ToolIcon mono={mono} icon={icon || (tool.catalogId ?? null)} logoId={logoId} size={size} />;
}

/** The plate of the tool a call went to: found by its server, else by the alias that prefixes the call's name. */
export function CallPlate({ call, tools, size = 26 }: { call: Pick<Call, "toolName" | "toolServerId">; tools: ToolRef[]; size?: number }) {
  const tool = tools.find((x) => x.id === call.toolServerId) ?? tools.find((x) => x.alias === call.toolName.split("__")[0]);
  if (tool) return <ToolPlate tool={tool} size={size} />;
  return <ToolIcon mono={call.toolName.slice(0, 2)} icon={null} size={size} />;
}

/**
 * A tool's health as StatusDot reads it. A source read with each person's
 * own account works as soon as one person connected theirs; `serves`, when
 * given, says the source works whatever its probe says.
 */
export function toolHealth(tool: Tool, serves?: boolean): string {
  return (serves ?? (tool.status === "ok" || (tool.grantMode === "personal" && (tool.people ?? 0) > 0))) ? "ok" : tool.status;
}

/** ok, when given, says the source works (a document source's index serves) whatever its probe says. */
export function ToolChip({ tool, ok: serves }: { tool: Tool; ok?: boolean }) {
  const health = toolHealth(tool, serves);
  return (
    <span className="inline-flex h-[26px] items-center gap-2 rounded-md border-[1.5px] border-ink bg-paper pl-0.5 pr-2 font-mono text-[12.5px] text-ink">
      <ToolPlate tool={tool} size={20} />
      {tool.alias}
      <Lamp tone={health === "ok" ? "good" : health === "needs_auth" ? "warn" : health === "unreachable" ? "bad" : "off"} />
    </span>
  );
}
