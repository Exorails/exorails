"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useRef, useState } from "react";
import { api, ApiError } from "@/lib/api";
import type { CatalogEntry, ConnectorField, ConnectorSpec, EnvView, Machine, Tool } from "@/lib/types";
import { fmtStars } from "@/lib/format";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Field, Input, Lamp, Panel, PanelHead, Rail, Select } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { Check, CloseButton, ErrorLine, HEADS, PANEL_IN, Pager, Pick, ROW_IN, SearchField, Stars, useFresh } from "./gateway-bits";
import { ToolIcon, monoOf } from "./tool-icon";
import { SSHDestination, parseSSHTarget, sshDestinations } from "./ssh-destination";

type Sel = { kind: "catalog"; entry: CatalogEntry } | { kind: "custom" } | null;
type Cfg = { sshPrivate: boolean; name: string; url: string; transport: string; auth: string; headerName: string; secretName: string; secretValue: string; ownApp: boolean; clientId: string; clientSecret: string; connector: Record<string, unknown>; secretPart: Record<string, string>; viaMachineId: string; viaRouteId: string; viaTarget: string };
type T = ReturnType<typeof useTranslations<"tools">>;

const emptyCfg: Cfg = { sshPrivate: false, name: "", url: "", transport: "http", auth: "none", headerName: "X-API-Key", secretName: "", secretValue: "", ownApp: false, clientId: "", clientSecret: "", connector: {}, secretPart: {}, viaMachineId: "", viaRouteId: "", viaTarget: "" };

// The rows of the tools list follow the width of their panel, not of the
// window: the catalogue opens beside it. Narrow, a row is the tool and its
// status over its credential and its actions; wide, it is one line. Owners
// and admins have an actions column, so their rows go to one line later.
const ROWS = {
  admin: {
    cols: "gap-x-3 gap-y-2 @[480px]:grid-cols-[minmax(0,1fr)_auto] @[920px]:grid-cols-[minmax(0,1.5fr)_minmax(0,0.9fr)_minmax(0,1.05fr)_260px] @[920px]:items-center",
    heads: "hidden @[920px]:grid",
    main: "@[480px]:col-start-1 @[480px]:row-start-1",
    auth: "pl-9 @[480px]:col-start-1 @[480px]:row-start-2 @[920px]:col-start-2 @[920px]:row-start-1 @[920px]:pl-0",
    status: "pl-9 @[480px]:col-start-2 @[480px]:row-start-1 @[480px]:max-w-[260px] @[480px]:pl-0 @[920px]:col-start-3 @[920px]:max-w-none",
    actions: "pl-9 @[480px]:col-start-2 @[480px]:row-start-2 @[480px]:justify-end @[480px]:pl-0 @[920px]:col-start-4 @[920px]:row-start-1",
  },
  member: {
    cols: "gap-x-3 gap-y-2 @[480px]:grid-cols-[minmax(0,1fr)_auto] @[700px]:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)_minmax(0,1fr)] @[700px]:items-center",
    heads: "hidden @[700px]:grid",
    main: "@[480px]:col-start-1 @[480px]:row-start-1",
    auth: "pl-9 @[480px]:col-start-1 @[480px]:row-start-2 @[700px]:col-start-2 @[700px]:row-start-1 @[700px]:pl-0",
    status: "pl-9 @[480px]:col-start-2 @[480px]:row-start-1 @[480px]:max-w-[260px] @[480px]:pl-0 @[700px]:col-start-3 @[700px]:max-w-none",
    actions: "",
  },
};

// What the page says under the list, each with its pixel icon.
const NOTES = ["probe", "vault", "readOnly"] as const;

/** The short name a catalogue entry gets unless the user picks one (same rule as the API). */
function defaultAlias(c: CatalogEntry): string {
  return c.id.toLowerCase().replace(/[^a-z0-9_-]+/g, "_").replace(/^[-_]+|[-_]+$/g, "").slice(0, 32);
}

/**
 * Where the gateway reaches the system from: the public internet, or one of
 * the machines attached to this environment. Picking a machine asks for the
 * address on its network — an existing route if there is one, otherwise a
 * host:port that becomes a route when the tool is added.
 */
function ReachVia({ machines, slug, cfg, setCfg, target, guess }: { machines: Machine[]; slug: string; cfg: Cfg; setCfg: (c: Cfg) => void; target: string; guess?: string }) {
  const t = useTranslations("tools.reach");
  const usable = machines.filter((m) => m.status !== "disabled");
  if (usable.length === 0) {
    return (
      <p className="m-0 text-[12.5px] leading-[1.5] text-dim">
        {t.rich("private", {
          target,
          link: (c) => (
            <Link href={`/gateways/${slug}/network`} className="px-link">
              {c}
            </Link>
          ),
        })}
      </p>
    );
  }
  const machine = usable.find((m) => m.id === cfg.viaMachineId);
  const routes = machine ? machine.routes.filter((r) => machine.routeIds == null || machine.routeIds.includes(r.id)) : [];
  const pickMachine = (id: string) => {
    const m = usable.find((x) => x.id === id);
    const allowed = m ? m.routes.filter((r) => m.routeIds == null || m.routeIds.includes(r.id)) : [];
    // One route and nothing typed yet: choose it, there is nothing to decide.
    setCfg({ ...cfg, viaMachineId: id, viaRouteId: allowed.length === 1 ? allowed[0].id : "", viaTarget: id && allowed.length === 0 ? cfg.viaTarget || guess || "" : "" });
  };
  return (
    <>
      <Field label={t("label")} hint={machine ? t("hintMachine", { who: machine.online ? t("gateway") : t("onceOnline", { name: machine.name }), name: machine.name }) : t("hintPublic")}>
        <Select value={cfg.viaMachineId} onChange={(e) => pickMachine(e.target.value)}>
          <option value="">{t("publicInternet")}</option>
          {usable.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name}
              {m.online ? "" : t("offline")}
            </option>
          ))}
        </Select>
      </Field>
      {machine && (
        <Field label={t("addressOn", { name: machine.name })} hint={routes.length > 0 ? t("hintRoutes") : t("hintHostPort")}>
          {routes.length > 0 && (
            <Select className="mb-2" value={cfg.viaRouteId} onChange={(e) => setCfg({ ...cfg, viaRouteId: e.target.value, viaTarget: e.target.value ? "" : cfg.viaTarget || guess || "" })}>
              <option value="">{t("another")}</option>
              {routes.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.host}:{r.port} ({r.name})
                </option>
              ))}
            </Select>
          )}
          {!cfg.viaRouteId && <Input mono value={cfg.viaTarget} placeholder={guess || "10.0.1.12:5432"} onChange={(e) => setCfg({ ...cfg, viaTarget: e.target.value })} />}
        </Field>
      )}
    </>
  );
}

/**
 * The credential to store: one string, or the JSON object a connector asked
 * for through its secret parts (a private key and its passphrase, say).
 */
function connectorSecret(spec: ConnectorSpec, cfg: Cfg): string {
  if (!spec.secretParts?.length) return cfg.secretValue;
  const filled: Record<string, string> = {};
  for (const f of spec.secretParts) {
    const v = (cfg.secretPart[f.key] ?? "").trim();
    if (v) filled[f.key] = v;
  }
  return Object.keys(filled).length ? JSON.stringify(filled) : "";
}

/** host:port read from whatever the form already knows, to prefill the route. */
function guessTarget(cfg: Cfg): string {
  // A connector's host and port fields (SSH, databases) make the whole target.
  const hostPort = cfg.connector.host && cfg.connector.port ? `${String(cfg.connector.host).trim()}:${String(cfg.connector.port).trim()}` : "";
  // The secret is a candidate only as a connection URL (postgres://…): a
  // password or a key must never be offered, shown or saved as a target.
  const dsn = cfg.secretValue.includes("://") ? cfg.secretValue : "";
  const candidates = [dsn, cfg.url, String(cfg.connector.baseUrl ?? ""), hostPort, String(cfg.connector.host ?? "")];
  for (const raw of candidates) {
    const v = raw.trim();
    if (!v) continue;
    try {
      const u = new URL(v.includes("://") ? v : `x://${v}`);
      if (u.hostname) return u.port ? `${u.hostname}:${u.port}` : u.hostname;
    } catch {
      // not an address: try the next candidate
    }
  }
  return "";
}

function isConnector(c: CatalogEntry): boolean {
  return c.kind === "connector" && !!c.connectorSpec;
}

function authLabel(t: T, c: CatalogEntry): string {
  if (isConnector(c) && c.authMode !== "oauth") return t("runs");
  switch (c.authMode) {
    case "oauth":
      return c.oauthReady === false ? (isConnector(c) ? t("notEnabled") : t("tokenOrApp")) : "OAuth";
    case "token":
      return t("apiKey");
    case "header":
      return t("keyIn", { header: c.headerName || t("aHeader") });
    case "url":
      return t("yourServer");
    default:
      return t("noAuth");
  }
}

// The label of a connector: the gateway runs its tools itself against the
// customer's system, nothing to install.
function RunsBadge() {
  const t = useTranslations("tools");
  return (
    <span className="px-chip px-chip-blue" title={t("runsTitle")}>
      {t("runs")}
    </span>
  );
}

function defaultConnectorConfig(fields: ConnectorField[]): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const f of fields) if (f.default !== undefined) out[f.key] = f.default;
  return out;
}

function probeLabel(t: T, c: CatalogEntry): { text: string; tone: "ok" | "warn" | "dim" } | null {
  if (c.source !== "registry") return null;
  switch (c.probeStatus) {
    case "ok":
      return { text: t("probe.answers", { n: c.probeTools ?? 0 }) + (c.probeReason ? t("probe.credentialAtCall") : ""), tone: "ok" };
    case "auth":
      return { text: t("probe.needsCredential"), tone: "ok" };
    case "unreachable":
    case "error":
      return { text: t("probe.noAnswer"), tone: "warn" };
    default:
      return { text: t("probe.notChecked"), tone: "dim" };
  }
}

/**
 * A gateway's tools: the catalogue to add from (curated servers, the MCP
 * Registry, the built-in connectors, a custom server) and the table of what
 * the gateway serves. Members see the table; owners and admins change it.
 */
export function ToolsPanel({ view, catalog, community, egressIps, machines = [], connected, oauthError, admin = true }: { view: EnvView; catalog: CatalogEntry[]; community: number; egressIps: string[]; machines?: Machine[]; connected: string | null; oauthError: string | null; admin?: boolean }) {
  const t = useTranslations("tools");
  const ts = useTranslations("common.status");
  const locale = useLocale();
  const num = (n: number) => n.toLocaleString(locale === "fr" ? "fr-FR" : "en-US");
  const statusText = (s: string) => (s === "ok" ? ts("ok") : s === "needs_auth" ? ts("needsAuth") : s === "unreachable" ? ts("unreachable") : ts("unknown"));
  const env = view.environment;
  const router = useRouter();
  const toast = useToast();
  const [open, setOpen] = useState(admin && view.tools.length === 0);
  const [query, setQuery] = useState("");
  // Results are tagged with the query they answer, so a stale answer never
  // shows for a newer query and no state reset is needed when typing.
  const [results, setResults] = useState<{ q: string; list: CatalogEntry[]; total: number } | null>(null);
  const [page, setPage] = useState(0);
  const PAGE = 40;
  const [sel, setSel] = useState<Sel>(null);
  const [kind, setKind] = useState<"all" | "internal">("all");
  const [cfg, setCfg] = useState<Cfg>(emptyCfg);
  const [error, setError] = useState<{ msg: string; field?: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [approving, setApproving] = useState<{ id: string; tools: string[]; timeout: number } | null>(null);
  const [savingApproval, setSavingApproval] = useState(false);
  // The entry being added in one click: its tile says it is being probed.
  const [quick, setQuick] = useState<string | null>(null);
  const formRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  // A row drops in only when a refresh brings a tool the list did not have.
  const fresh = useFresh(view.tools.map((tool) => tool.id));
  useEffect(() => {
    if (connected) toast(t("connectedToast", { name: connected }), "ok");
    if (oauthError) toast(oauthError, "bad");
  }, [connected, oauthError, toast, t]);

  // Bring the setup form into view when the user picks an entry (or "Custom
  // tool"). The form mounts in the same commit, so wait one frame.
  useEffect(() => {
    if (!sel) return;
    const frame = requestAnimationFrame(() => {
      const reduce = typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      formRef.current?.scrollIntoView({ behavior: reduce ? "auto" : "smooth", block: "start" });
    });
    return () => cancelAnimationFrame(frame);
  }, [sel]);

  // Search the whole catalogue (curated + MCP Registry) server-side, debounced.
  const trimmed = query.trim();
  useEffect(() => {
    if (trimmed.length < 2) return;
    const ctl = new AbortController();
    const timer = setTimeout(async () => {
      try {
        const res = await api<{ catalog: CatalogEntry[]; total: number }>(`/v1/catalog?q=${encodeURIComponent(trimmed)}&limit=${PAGE}&offset=${page * PAGE}`, { signal: ctl.signal });
        setResults({ q: trimmed, list: res.catalog, total: res.total });
      } catch (err) {
        if ((err as Error).name !== "AbortError") setResults({ q: trimmed, list: [], total: 0 });
      }
    }, 220);
    return () => {
      clearTimeout(timer);
      ctl.abort();
    };
  }, [trimmed, page]);

  const refresh = () => router.refresh();
  const q = trimmed.toLowerCase();
  const curated = catalog.filter((c) => !q || (c.name + " " + c.description).toLowerCase().includes(q));
  const remote = trimmed.length >= 2 && results?.q === trimmed ? results.list : null;
  const searching = trimmed.length >= 2 && remote === null;
  const rows = (remote ?? curated).filter((c) => kind === "all" || c.kind === "connector");
  const added = new Set(view.tools.map((tool) => tool.catalogId).filter(Boolean));
  const aliases = new Set(view.tools.map((tool) => tool.alias));
  // A kind already here (a second Drive account, a second database) is
  // added again under a free name, as the API would pick it.
  const freeAlias = (base: string) => {
    if (!aliases.has(base)) return base;
    for (let n = 2; ; n++) {
      const suffix = `-${n}`;
      const name = base.slice(0, 32 - suffix.length).replace(/-+$/, "") + suffix;
      if (!aliases.has(name)) return name;
    }
  };

  const openCatalogue = () => {
    setOpen(true);
    setSel(null);
    setError(null);
    // The field mounts with the panel: focus it once it is there.
    requestAnimationFrame(() => searchRef.current?.focus());
  };
  const closeCatalogue = () => {
    setOpen(false);
    setSel(null);
    setError(null);
  };

  const pick = (c: CatalogEntry) => {
    setError(null);
    if (c.authMode === "none") {
      // Nothing to fill in: added and probed at once.
      if (busy) return;
      setSel(null);
      setQuick(c.id);
      return addTool({ catalogId: c.id });
    }
    setSel({ kind: "catalog", entry: c });
    const name = added.has(c.id) ? freeAlias(defaultAlias(c)) : defaultAlias(c);
    if (isConnector(c)) {
      setCfg({ ...emptyCfg, name, connector: defaultConnectorConfig(c.connectorSpec!.fields) });
      return;
    }
    const needsToken = c.authMode === "oauth" && c.oauthReady === false;
    setCfg({
      ...emptyCfg,
      name,
      url: c.url,
      transport: c.transport || "http",
      auth: c.authMode === "token" || needsToken ? "token" : c.authMode === "header" ? "header" : "none",
      headerName: c.headerName || "X-API-Key",
      secretName: c.secretName ?? "",
    });
  };

  async function addTool(body: Record<string, unknown>) {
    setBusy(true);
    setError(null);
    try {
      const res = await api<{ tool: Tool }>(`/v1/environments/${env.slug}/tools`, { method: "POST", body });
      setSel(null);
      const tool = res.tool;
      if (tool.authMode === "oauth" && tool.grantMode === "personal") {
        // Mail and calendars: each person connects their own, the admin
        // included, when they choose to.
        toast(t("accounts.addedPersonal", { name: tool.label || tool.alias }), "ok");
        refresh();
        return;
      }
      if (tool.authMode === "oauth") {
        // Start the authorization right away.
        const start = await api<{ authorizeUrl: string }>(`/v1/environments/${env.slug}/tools/${tool.id}/oauth/start`, { method: "POST" });
        window.location.assign(start.authorizeUrl);
        return;
      }
      const where = tool.kind === "connector" ? t("runsForYou") : tool.secretId ? t("keyInSecrets") : "";
      toast(t("addedVerified", { name: tool.label || tool.alias, n: tool.toolCount }) + where, "ok");
      refresh();
    } catch (err) {
      const ae = err as ApiError;
      setError({ msg: ae.message, field: ae.field });
    } finally {
      setBusy(false);
      setQuick(null);
    }
  }

  const authorize = async (tool: Tool) => {
    try {
      const start = await api<{ authorizeUrl: string }>(`/v1/environments/${env.slug}/tools/${tool.id}/oauth/start`, { method: "POST" });
      window.location.assign(start.authorizeUrl);
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  // A probe opens a real connection to the server and can take twenty
  // seconds. The row says so while it runs, in the Status column where the
  // answer will land.
  const [probing, setProbing] = useState<string | null>(null);
  const probe = async (tool: Tool) => {
    setProbing(tool.id);
    try {
      const res = await api<{ status: string; reason: string; toolCount: number }>(`/v1/environments/${env.slug}/tools/${tool.id}/probe`, { method: "POST" });
      toast(res.status === "ok" ? t("probeOk", { name: tool.alias, n: res.toolCount }) : `${tool.alias}: ${statusText(res.status)}${res.reason ? " — " + res.reason : ""}`, res.status === "ok" ? "ok" : "bad");
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setProbing(null);
    }
  };
  // The name agents see (the tools' prefix) and the one people see (label):
  // a second source of the same kind is told apart by both.
  const [renaming, setRenaming] = useState<{ id: string; name: string; label: string } | null>(null);
  const rename = async (tool: Tool, name: string, label: string) => {
    const next = name.trim();
    const shown = label.trim();
    const body: Record<string, string> = {};
    if (next && next !== tool.alias) body.name = next;
    if (shown && shown !== (tool.label ?? "")) body.label = shown;
    if (Object.keys(body).length === 0) return setRenaming(null);
    try {
      const res = await api<{ tool: Tool }>(`/v1/environments/${env.slug}/tools/${tool.id}`, { method: "PATCH", body });
      setRenaming(null);
      toast(t("renamed", { name: res.tool.alias }), "ok");
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  // The shared account a tool uses, as the probe learnt it.
  const accountOf = (tool: Tool) => (typeof tool.connectorConfig?.account === "string" && tool.connectorConfig.account) || tool.label || tool.alias;
  // Disconnecting a shared account deletes its authorization from this
  // gateway's vault; the tool stays, waiting for another one.
  const disconnect = async (tool: Tool) => {
    const account = accountOf(tool);
    if (!confirm(t("disconnectConfirm", { account, gateway: env.name }))) return;
    try {
      await api(`/v1/environments/${env.slug}/tools/${tool.id}/oauth/revoke`, { method: "POST" });
      toast(t("disconnected", { account }), "ok");
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  const remove = async (tool: Tool) => {
    if (!confirm(t("removeConfirm", { name: tool.alias }))) return;
    try {
      await api(`/v1/environments/${env.slug}/tools/${tool.id}`, { method: "DELETE" });
      toast(t("removed"), "ok");
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };

  const total = results?.q === trimmed ? results.total : 0;
  const pages = Math.max(1, Math.ceil(total / PAGE));
  const catalogTitle = remote ? t("results", { n: total }) : view.tools.length === 0 ? t("firstSource") : t("catalogue");
  const setGrantMode = async (tool: Tool, mode: string) => {
    const name = tool.label || tool.alias;
    const ask = mode === "personal" ? t("accounts.switchPersonal", { name }) : t("accounts.switchShared", { name });
    if (!confirm(ask)) return;
    try {
      await api(`/v1/environments/${env.slug}/tools/${tool.id}`, { method: "PATCH", body: { grantMode: mode } });
      toast(t("accounts.switched", { name, mode: mode === "personal" ? t("accounts.personal") : t("accounts.shared") }), "ok");
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    }
  };
  const saveApprovals = async (tool: Tool) => {
    if (!approving || approving.id !== tool.id) return;
    setSavingApproval(true);
    try {
      await api(`/v1/environments/${env.slug}/tools/${tool.id}`, {
        method: "PATCH",
        body: { approvalTools: approving.tools, approvalTimeoutSeconds: approving.timeout },
      });
      toast(t("approvalsSaved"), "ok");
      setApproving(null);
      refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setSavingApproval(false);
    }
  };
  const selEntry = sel?.kind === "catalog" ? sel.entry : null;
  const selConnector = selEntry && isConnector(selEntry) ? selEntry.connectorSpec! : null;
  const isSSH = selEntry?.connector === "ssh";
  const privateSSH = isSSH && cfg.sshPrivate;
  const sshRoute = privateSSH ? sshDestinations(machines).find((d) => d.machine.id === cfg.viaMachineId && d.route.id === cfg.viaRouteId)?.route : undefined;
  // A declared destination supplies the host and port (shown read-only, the
  // manual address kept aside); without one, the host is typed and a machine
  // chosen below reaches it, as for any connector.
  // In a private network the destination decides the host and port (shown
  // read-only): a declared route, or the address typed for a machine, whose
  // route is created when the tool is added.
  const sshTyped = privateSSH && !sshRoute && cfg.viaMachineId ? parseSSHTarget(cfg.viaTarget) : null;
  const sshTarget = sshRoute ?? sshTyped;
  const connectorConfig = privateSSH ? { ...cfg.connector, host: sshTarget?.host ?? "", port: sshTarget?.port ?? "" } : cfg.connector;
  const sshRouteTarget = sshTyped ? `${sshTyped.host.includes(":") ? `[${sshTyped.host}]` : sshTyped.host}:${sshTyped.port}` : undefined;
  // A SaaS connector (Gmail, Outlook…): no secret to paste, an authorize
  // button instead, and no private-network reach (the provider is public).
  const selOAuthConn = !!selConnector && selConnector.secretKind === "oauth";
  const selNeedsToken = !!selEntry && selEntry.authMode === "oauth" && selEntry.oauthReady === false;
  const showOAuthButton = (!selConnector || selOAuthConn) && !!selEntry && selEntry.authMode === "oauth" && !selNeedsToken;
  const connectorBody = (): Record<string, unknown> => (selOAuthConn && selEntry ? { connector: selEntry.connector, connectorConfig: cfg.connector } : {});
  const showKeyForm = !selConnector && (cfg.auth === "token" || cfg.auth === "header" || (!!selEntry && (selEntry.authMode === "token" || selEntry.authMode === "header" || selEntry.authMode === "url")));
  const setConnField = (key: string, value: unknown) => setCfg((c) => ({ ...c, connector: { ...c.connector, [key]: value } }));
  const look = admin ? ROWS.admin : ROWS.member;
  const showCatalogue = admin && open;
  const cancel = (
    <Button variant="outline" onClick={() => setSel(null)}>
      {t("cancel")}
    </Button>
  );
  return (
    <div className={`mt-5 grid grid-cols-1 items-start gap-4 ${showCatalogue ? "min-[1240px]:grid-cols-[minmax(0,1fr)_minmax(0,440px)]" : ""}`}>
      {showCatalogue && (
        <Panel size="sm" lift className="min-w-0 min-[1240px]:col-start-2 min-[1240px]:row-start-1" style={PANEL_IN}>
          <PanelHead title={catalogTitle} action={<CloseButton label={t("closeCatalogue")} onClick={closeCatalogue} />}>
            {searching && (
              <span role="status" className="text-[12.5px] text-dim">
                {t("searching")}
              </span>
            )}
          </PanelHead>
          <div className="px-3 pt-3.5">
            <SearchField
              inputRef={searchRef}
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setPage(0);
              }}
              placeholder={community > 0 ? t("searchPlaceholder", { curated: catalog.length, community: num(community) }) : t("searchSimple")}
              aria-label={t("searchSimple")}
            />
            <div className="mt-3 flex flex-wrap gap-1.5">
              {(["all", "internal"] as const).map((id) => (
                <Pick key={id} on={kind === id} onClick={() => setKind(id)}>
                  {id === "all" ? t("filterAll") : t("filterInternal")}
                </Pick>
              ))}
            </div>
          </div>
          {/* The tiles scroll inside the panel, so the tools stay in sight next to them. */}
          <div className="mt-2 max-h-[480px] overflow-y-auto px-3 pb-3 pt-1">
            <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fill, minmax(min(100%, 180px), 1fr))" }}>
              {rows.map((c) => {
                const isAdded = added.has(c.id);
                const on = sel?.kind === "catalog" && sel.entry.id === c.id;
                const pl = probeLabel(t, c);
                return (
                  <button key={c.id} type="button" onClick={() => pick(c)} aria-pressed={on} className={`flex min-w-0 cursor-pointer flex-col rounded-lg border-[1.5px] border-ink bg-paper px-2 pb-2 pt-[7px] text-left ${on ? "shadow-[3px_3px_0_var(--accent)]" : "hover:bg-ground"}`}>
                    <span className="flex h-[26px] items-center justify-between gap-2">
                      <ToolIcon mono={c.mono} icon={c.icon} logoId={c.hasLogo ? c.id : null} size={26} />
                      {c.verified && <Chip>{t("verified")}</Chip>}
                    </span>
                    <span className="mt-1 truncate text-[13px] font-semibold leading-[17px] text-ink">{c.name}</span>
                    {c.registryName && <span className="truncate font-mono text-[12px] leading-4 text-dim">{c.registryName}</span>}
                    <span className="mt-0.5 line-clamp-2 text-[12.5px] leading-[1.4] text-text">{c.description}</span>
                    <span className="mt-auto flex flex-wrap items-center gap-x-2 gap-y-1 pt-1.5 text-[12px] leading-4 text-dim">
                      {quick === c.id && busy ? (
                        <span role="status" className="px-term inline-flex h-[21px] items-center gap-[7px] rounded-[5px] px-2 text-[12px] leading-none">
                          <span aria-hidden="true" className="px-term-prompt px-live h-[7px] w-[7px] flex-none bg-current" />
                          {t("table.probingShort")}
                        </span>
                      ) : isAdded ? (
                        <span className="font-semibold text-accent">{t("addAnother")}</span>
                      ) : isConnector(c) ? (
                        <>
                          {typeof c.stars === "number" && <Stars>{fmtStars(c.stars)}</Stars>}
                          <RunsBadge />
                        </>
                      ) : (
                        <>
                          {typeof c.stars === "number" && <Stars>{fmtStars(c.stars)}</Stars>}
                          <span>{authLabel(t, c)}</span>
                          {pl && (
                            <span className="inline-flex items-center gap-1.5">
                              <Lamp tone={pl.tone === "ok" ? "good" : pl.tone === "warn" ? "warn" : "off"} />
                              {pl.text}
                            </span>
                          )}
                        </>
                      )}
                    </span>
                  </button>
                );
              })}
              <button
                type="button"
                onClick={() => {
                  setSel({ kind: "custom" });
                  setError(null);
                  setCfg({ ...emptyCfg });
                }}
                aria-pressed={sel?.kind === "custom"}
                className={`col-span-full flex min-h-[62px] cursor-pointer items-center gap-2.5 rounded-lg border-[1.5px] border-dashed border-ink bg-paper px-2.5 py-2 text-left ${sel?.kind === "custom" ? "shadow-[3px_3px_0_var(--accent)]" : "hover:bg-ground"}`}
              >
                <span className="px-plate text-ink">
                  <Pix name="plug" />
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block text-[13.5px] font-semibold leading-[18px] text-ink">{t("customTitle")}</span>
                  <span className="block text-[12.5px] leading-4 text-text">{t("customBody")}</span>
                </span>
                <Chip className="max-[420px]:hidden">{t("yourServer")}</Chip>
              </button>
            </div>
            {rows.length === 0 && !searching && <p className="m-0 mt-3 text-[13px] leading-[1.45] text-dim">{t("noMatch")}</p>}
          </div>
          {error && !sel && <ErrorLine className="px-3 pb-3">{error.msg}</ErrorLine>}
          {remote && pages > 1 && (
            <Pager
              range={t("pageOf", { from: num(page * PAGE + 1), to: num(Math.min((page + 1) * PAGE, total)), total: num(total) })}
              previous={t("previous")}
              next={t("next")}
              onPrevious={page === 0 ? undefined : () => setPage(page - 1)}
              onNext={page + 1 >= pages ? undefined : () => setPage(page + 1)}
            />
          )}

          {sel && (
            <div ref={formRef} className="grid scroll-mt-4 gap-x-7 gap-y-5 border-t-[1.5px] border-ink p-3.5 max-md:scroll-mt-[72px]" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 300px), 1fr))" }}>
              <div className="grid min-w-0 content-start gap-3.5">
                {selEntry ? (
                  <div className="flex items-start gap-2.5">
                    <ToolIcon mono={selEntry.mono} icon={selEntry.icon} logoId={selEntry.hasLogo ? selEntry.id : null} />
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                        <div className="text-[15px] font-semibold leading-[1.3] text-ink">{selEntry.name}</div>
                        {typeof selEntry.stars === "number" && <Stars>{fmtStars(selEntry.stars)}</Stars>}
                      </div>
                      <div className="mt-0.5 text-[13px] leading-[1.45] text-text">{selEntry.description}</div>
                      {(selEntry.websiteUrl || selEntry.docsUrl) && (
                        <a href={selEntry.docsUrl || selEntry.websiteUrl || "#"} target="_blank" rel="noreferrer" className="px-link mt-1 inline-block text-[12.5px]">
                          {selEntry.docsUrl ? t("documentation") : t("website")}
                        </a>
                      )}
                    </div>
                  </div>
                ) : (
                  <div className="flex items-start gap-2.5">
                    <span className="px-plate h-8 w-8 text-ink">
                      <Pix name="plug" />
                    </span>
                    <div className="min-w-0">
                      <div className="text-[15px] font-semibold leading-[1.3] text-ink">{t("customTool")}</div>
                      <div className="mt-0.5 text-[13px] leading-[1.45] text-text">{t("customToolBody")}</div>
                    </div>
                  </div>
                )}
                {selEntry && added.has(selEntry.id) && <p className="m-0 max-w-[68ch] text-[13px] leading-[1.5] text-text">{t("anotherOne", { name: selEntry.name })}</p>}
                <Field label={t("name")} error={error?.field === "name" ? error.msg : null} hint={sel.kind === "custom" ? t("nameHintCustom") : t("nameHint", { def: selEntry ? defaultAlias(selEntry) : t("catalogueId") })}>
                  <Input mono aria-label={t("name")} value={cfg.name} onChange={(e) => setCfg({ ...cfg, name: e.target.value })} placeholder={selEntry ? defaultAlias(selEntry) : "my-server"} />
                </Field>
                {selConnector && (
                  <div className="grid gap-2.5 rounded-lg border-[1.5px] border-ink bg-ground p-3">
                    <div className="flex">
                      <RunsBadge />
                    </div>
                    <p className="m-0 text-[13px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
                      {selOAuthConn ? (selConnector.personal ? t("oauthPersonalBody", { name: selConnector.name }) : t("oauthConnectorBody", { name: selConnector.name })) : t("runsBody", { name: selConnector.name })}
                    </p>
                    {isSSH && <SSHDestination machines={machines} slug={view.environment.slug} privateNetwork={cfg.sshPrivate} machineId={cfg.viaMachineId} routeId={cfg.viaRouteId} target={cfg.viaTarget} onChange={(sshPrivate, viaMachineId, viaRouteId, viaTarget) => setCfg({ ...cfg, sshPrivate, viaMachineId, viaRouteId, viaTarget })} />}
                    {!selOAuthConn && !privateSSH && <ReachVia machines={machines} slug={view.environment.slug} cfg={cfg} setCfg={setCfg} target={selConnector.name} guess={guessTarget(cfg)} />}
                    {!selOAuthConn && !privateSSH && egressIps.length > 0 && !cfg.viaMachineId && (
                      <p className="m-0 text-[12.5px] leading-[1.5] text-dim">{t.rich("firewall", { name: selConnector.name, ips: egressIps.join(", "), ip: (c) => <span className="font-mono text-ink">{c}</span> })}</p>
                    )}
                  </div>
                )}
                {selEntry?.authMode === "url" && (
                  <p className="m-0 text-[13px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
                    {t("selfHosted", { name: selEntry.name.replace(/ \(self-hosted server\)$/, "") })}
                  </p>
                )}
                {(sel.kind === "custom" || selEntry?.authMode === "url") && (
                  <Field label={t("serverUrl")} error={error?.field === "url" ? error.msg : null}>
                    <Input mono aria-label={t("serverUrl")} value={cfg.url} onChange={(e) => setCfg({ ...cfg, url: e.target.value })} placeholder="https://mcp.example.dev/mcp" />
                  </Field>
                )}
                {(sel.kind === "custom" || selEntry?.authMode === "url") && machines.length > 0 && <ReachVia machines={machines} slug={view.environment.slug} cfg={cfg} setCfg={setCfg} target={t("thisServer")} guess={guessTarget(cfg)} />}
                {sel.kind === "custom" && (
                  <div className="grid gap-3" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 150px), 1fr))" }}>
                    <Field label={t("transport")}>
                      <Select aria-label={t("transport")} value={cfg.transport} onChange={(e) => setCfg({ ...cfg, transport: e.target.value })}>
                        <option value="http">Streamable HTTP</option>
                        <option value="sse">SSE</option>
                      </Select>
                    </Field>
                    <Field label={t("authentication")}>
                      <Select aria-label={t("authentication")} value={cfg.auth} onChange={(e) => setCfg({ ...cfg, auth: e.target.value })}>
                        <option value="none">{t("authNone")}</option>
                        <option value="token">{t("authBearer")}</option>
                        <option value="header">{t("authHeader")}</option>
                        <option value="oauth">OAuth</option>
                      </Select>
                    </Field>
                  </div>
                )}
                {selEntry && selEntry.authMode !== "url" && !selConnector && (
                  <div className="break-all font-mono text-[12px] leading-[1.5] text-dim">
                    {selEntry.url}
                    {error?.field === "url" && <ErrorLine className="mt-1 font-sans">{error.msg}</ErrorLine>}
                  </div>
                )}
              </div>
              <div className="grid min-w-0 content-start gap-3.5">
                {selConnector && selEntry && (
                  <>
                    {selOAuthConn ? (
                      selConnector.fields.length > 0 && <div className="eyebrow">{t("options")}</div>
                    ) : (
                      <div className="eyebrow">
                        {selConnector.secretLabel}
                        {selConnector.secretOptional ? t("optional") : ""}
                      </div>
                    )}
                    {!selOAuthConn &&
                      (selConnector.secretParts?.length ? (
                        <>
                          {selConnector.secretParts.map((f, i) => (
                            <Field key={f.key} label={f.label} hint={f.hint} error={i === 0 && error?.field === "secretValue" ? error.msg : null}>
                              {f.type === "textarea" ? (
                                // A private key is multi-line: a one-line input
                                // silently drops the newlines and the key is
                                // then unreadable.
                                <textarea
                                  className="px-field font-mono text-[12.5px] leading-[1.5]"
                                  rows={5}
                                  spellCheck={false}
                                  aria-label={f.label}
                                  value={cfg.secretPart[f.key] ?? ""}
                                  placeholder={f.placeholder}
                                  onChange={(e) => setCfg({ ...cfg, secretPart: { ...cfg.secretPart, [f.key]: e.target.value } })}
                                />
                              ) : (
                                <Input mono type="password" aria-label={f.label} value={cfg.secretPart[f.key] ?? ""} placeholder={f.placeholder} onChange={(e) => setCfg({ ...cfg, secretPart: { ...cfg.secretPart, [f.key]: e.target.value } })} />
                              )}
                            </Field>
                          ))}
                          <p className="m-0 flex items-start gap-2 text-[12.5px] leading-[1.5] text-dim">
                            <Pix name="lock" scale={1} className="mt-[3px]" />
                            {t("vaultNote")}
                          </p>
                        </>
                      ) : (
                        <Field label={selConnector.secretLabel} error={error?.field === "secretValue" ? error.msg : null} hint={selConnector.secretOptional ? t("secretOptionalHint") : t("secretHint")}>
                          <Input mono type="password" aria-label={selConnector.secretLabel} value={cfg.secretValue} onChange={(e) => setCfg({ ...cfg, secretValue: e.target.value })} placeholder={selConnector.secretHint} />
                        </Field>
                      ))}
                    {selConnector.fields.map((f) => {
                      const val = connectorConfig[f.key];
                      if (f.type === "boolean") {
                        return (
                          <Check key={f.key} checked={val === undefined ? !!f.default : !!val} onChange={(e) => setConnField(f.key, e.target.checked)}>
                            {f.label}
                            {f.hint && <span className="block text-[12.5px] leading-[1.45] text-dim">{f.hint}</span>}
                          </Check>
                        );
                      }
                      return (
                        <Field key={f.key} label={f.label} hint={f.hint}>
                          {f.type === "textarea" ? (
                            <textarea className="px-field font-mono text-[13px]" rows={3} aria-label={f.label} value={String(val ?? "")} placeholder={f.placeholder} onChange={(e) => setConnField(f.key, e.target.value)} />
                          ) : f.type === "select" ? (
                            <Select aria-label={f.label} value={String(val ?? f.default ?? "")} onChange={(e) => setConnField(f.key, e.target.value)}>
                              {(f.options ?? []).map((o) => (
                                <option key={o} value={o}>
                                  {o}
                                </option>
                              ))}
                            </Select>
                          ) : (
                            <Input readOnly={privateSSH && (f.key === "host" || f.key === "port")} aria-label={f.label} mono={f.type !== "text"} type={f.type === "number" ? "number" : "text"} value={String(val ?? "")} placeholder={f.placeholder} onChange={(e) => setConnField(f.key, f.type === "number" ? Number(e.target.value) : e.target.value)} />
                          )}
                        </Field>
                      );
                    })}
                    {!selOAuthConn && (
                      <div className="mt-1 flex flex-wrap items-center gap-2.5">
                        <Button disabled={busy || (privateSSH && !sshTarget) || (!connectorSecret(selConnector, cfg) && !selConnector.secretOptional)} onClick={() => addTool({ catalogId: selEntry.id, name: cfg.name.trim() || undefined, connector: selEntry.connector, connectorConfig, secretValue: connectorSecret(selConnector, cfg), machineId: cfg.viaMachineId || undefined, routeId: cfg.viaRouteId || undefined, routeTarget: privateSSH ? sshRouteTarget : cfg.viaTarget.trim() || undefined })}>
                          {busy ? t("connecting") : t("connectVerify")}
                        </Button>
                        {cancel}
                      </div>
                    )}
                  </>
                )}
                {showOAuthButton && selEntry && (
                  <>
                    <div className="eyebrow">{t("authorization")}</div>
                    <p className="m-0 text-[14px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
                      {selConnector?.personal ? t("oauthPersonalNext", { name: selEntry.name }) : t("oauthBody", { name: selEntry.name })}
                    </p>
                    <div className="flex flex-wrap items-center gap-2.5">
                      <Button disabled={busy} onClick={() => addTool({ catalogId: selEntry.id, name: cfg.name.trim() || undefined, ...connectorBody() })}>
                        {selConnector?.personal ? t("addName", { name: selEntry.name }) : t("authorizeWith", { name: selEntry.name })}
                      </Button>
                      {cancel}
                    </div>
                  </>
                )}
                {selEntry?.authMode === "url" && selEntry.oauthIssuer && !cfg.ownApp && (
                  <p className="m-0 text-[13px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
                    {t("urlOAuthHint", { name: selEntry.name })}{" "}
                    <Button variant="link" onClick={() => setCfg({ ...cfg, ownApp: true, auth: "oauth" })}>
                      {t("useOwnApp")}
                    </Button>
                    .
                  </p>
                )}
                {selNeedsToken && selEntry && (
                  <p className="m-0 text-[13px] leading-[1.5] text-text" style={{ textWrap: "pretty" }}>
                    {t(selOAuthConn ? "notEnabledBody" : "needsTokenBefore", { name: selEntry.name })}
                    {cfg.ownApp ? "" : t("orUse")}
                    {!cfg.ownApp && (
                      <Button variant="link" onClick={() => setCfg({ ...cfg, ownApp: true, auth: "oauth" })}>
                        {t("useOwnApp")}
                      </Button>
                    )}
                    .
                  </p>
                )}
                {cfg.ownApp && selEntry && (
                  <>
                    <div className="eyebrow">{t("yourApp")}</div>
                    <Field label={t("clientId")} error={error?.field === "oauthClientId" ? error.msg : null}>
                      <Input mono aria-label={t("clientId")} value={cfg.clientId} onChange={(e) => setCfg({ ...cfg, clientId: e.target.value })} />
                    </Field>
                    <Field label={t("clientSecret")} hint={t("clientSecretHint")}>
                      <Input mono type="password" aria-label={t("clientSecret")} value={cfg.clientSecret} onChange={(e) => setCfg({ ...cfg, clientSecret: e.target.value })} />
                    </Field>
                    <div className="flex flex-wrap items-center gap-2.5">
                      <Button disabled={busy || !cfg.clientId || (selEntry.authMode === "url" && !cfg.url.trim())} onClick={() => addTool({ catalogId: selEntry.id, name: cfg.name.trim() || undefined, auth: "oauth", url: selEntry.authMode === "url" ? cfg.url.trim() : undefined, oauthClientId: cfg.clientId, oauthClientSecret: cfg.clientSecret, ...connectorBody() })}>
                        {t("authorizeWith", { name: selEntry.name })}
                      </Button>
                      {selOAuthConn || selEntry.authMode === "url" ? (
                        <Button variant="outline" onClick={() => setCfg({ ...cfg, ownApp: false, auth: selEntry.authMode === "url" ? "none" : cfg.auth })}>
                          {t("cancel")}
                        </Button>
                      ) : (
                        <Button variant="outline" onClick={() => setCfg({ ...cfg, ownApp: false, auth: "token" })}>
                          {t("useToken")}
                        </Button>
                      )}
                    </div>
                  </>
                )}
                {showKeyForm && !cfg.ownApp && (
                  <>
                    <div className="eyebrow">{selEntry?.authMode === "url" ? t("secretOptionalTitle") : cfg.auth === "header" ? t("headerAndKey") : t("apiKeyTitle")}</div>
                    {cfg.auth === "header" && (
                      <Field label={t("headerName")} error={error?.field === "headerName" ? error.msg : null}>
                        <Input mono aria-label={t("headerName")} value={cfg.headerName} onChange={(e) => setCfg({ ...cfg, headerName: e.target.value })} placeholder="X-API-Key" />
                      </Field>
                    )}
                    <Field label={t("secretName")}>
                      <Input mono aria-label={t("secretName")} value={cfg.secretName} onChange={(e) => setCfg({ ...cfg, secretName: e.target.value })} placeholder="API_TOKEN" />
                    </Field>
                    <Field label={t("value")} error={error?.field === "secretValue" ? error.msg : null} hint={t("valueHint", { how: cfg.auth === "header" ? cfg.headerName || t("theHeader") : "Authorization: Bearer" })}>
                      <Input mono type="password" aria-label={t("value")} value={cfg.secretValue} onChange={(e) => setCfg({ ...cfg, secretValue: e.target.value })} placeholder={selEntry?.secretHint || t("tokenValue")} />
                    </Field>
                  </>
                )}
                {!showOAuthButton && !cfg.ownApp && !selConnector && (
                  <div className="mt-1 flex flex-wrap items-center gap-2.5">
                    <Button
                      disabled={busy}
                      onClick={() =>
                        addTool(
                          selEntry
                            ? { catalogId: selEntry.id, name: cfg.name.trim() || undefined, url: cfg.url, auth: selNeedsToken ? "token" : cfg.auth === "header" ? "header" : undefined, headerName: cfg.headerName, secretName: cfg.secretName, secretValue: cfg.secretValue, machineId: cfg.viaMachineId || undefined, routeId: cfg.viaRouteId || undefined, routeTarget: cfg.viaTarget.trim() || undefined }
                            : { name: cfg.name, url: cfg.url, transport: cfg.transport, auth: cfg.auth, headerName: cfg.headerName, secretName: cfg.secretName, secretValue: cfg.secretValue, machineId: cfg.viaMachineId || undefined, routeId: cfg.viaRouteId || undefined, routeTarget: cfg.viaTarget.trim() || undefined },
                        )
                      }
                    >
                      {busy ? t("probing") : t("addVerify")}
                    </Button>
                    {cancel}
                  </div>
                )}
                {busy && <Rail size="sm" />}
                {error && (!error.field || !["name", "url", "headerName", "secretValue", "oauthClientId"].includes(error.field)) && <ErrorLine>{error.msg}</ErrorLine>}
              </div>
            </div>
          )}
        </Panel>
      )}

      <div className="grid min-w-0 gap-3.5 min-[1240px]:col-start-1 min-[1240px]:row-start-1">
        <Panel size="sm" className="@container">
          <PanelHead
            title={t("title")}
            count={view.tools.length}
            action={
              admin ? (
                <Button size="sm" variant={open ? "outline" : "ink"} aria-expanded={open} onClick={open ? closeCatalogue : openCatalogue}>
                  {!open && <Pix name="plus" />}
                  {open ? t("closeCatalogue") : t("addTool")}
                </Button>
              ) : undefined
            }
          />
          {view.tools.length > 0 ? (
            <>
              <div aria-hidden="true" className={`${HEADS} ${look.heads} ${look.cols} h-[30px] items-center border-b-[1.5px] border-dashed border-[color:var(--dash)] px-3.5`}>
                <span>{t("table.name")}</span>
                <span>{t("table.auth")}</span>
                <span>{t("table.status")}</span>
                {admin && <span />}
              </div>
              <ul className="m-0 list-none overflow-hidden p-0">
                {view.tools.map((tool, i) => {
                  const { mono, icon, logoId } = monoOf(tool, catalog);
                  const secret = view.secrets.find((s) => s.id === tool.secretId);
                  const builtIn = tool.kind === "connector";
                  const personal = tool.authMode === "oauth" && tool.grantMode === "personal";
                  const account = tool.grantMode !== "personal" && typeof tool.connectorConfig?.account === "string" ? tool.connectorConfig.account : "";
                  // A shared account that works, or did: it can be disconnected.
                  const disconnectable = admin && tool.authMode === "oauth" && !personal && (tool.status === "ok" || tool.status === "needs_auth") && typeof tool.connectorConfig?.account === "string";
                  const probingThis = probing === tool.id;
                  const answers = !personal && tool.status === "ok";
                  // A connector's type is said only when its label does not already say it.
                  const where = builtIn ? (tool.connector && tool.connector.toLowerCase() !== tool.label.toLowerCase() ? tool.connector : "") : tool.url;
                  return (
                    <li key={tool.id} className={`grid ${look.cols} px-3.5 py-2.5 ${i > 0 ? "px-rule" : ""}`} style={fresh.has(tool.id) ? ROW_IN : undefined}>
                      <div className={`flex min-w-0 items-start gap-2.5 ${look.main}`}>
                        <ToolIcon mono={mono} icon={icon} logoId={logoId} size={26} />
                        <div className="min-w-0 flex-1">
                          {renaming?.id === tool.id ? (
                            <form
                              className="flex flex-wrap items-center gap-1.5"
                              onSubmit={(e) => {
                                e.preventDefault();
                                void rename(tool, renaming.name, renaming.label);
                              }}
                            >
                              <Input autoFocus aria-label={t("name")} value={renaming.name} onChange={(e) => setRenaming({ ...renaming, name: e.target.value })} className="min-h-[28px] min-w-[120px] flex-1 py-[2px] font-mono text-[12.5px]" />
                              <Input aria-label={t("table.label")} placeholder={t("table.label")} value={renaming.label} onChange={(e) => setRenaming({ ...renaming, label: e.target.value })} className="min-h-[28px] min-w-[120px] flex-1 py-[2px] text-[12.5px]" />
                              <Button size="sm" type="submit">
                                {t("table.save")}
                              </Button>
                              <Button size="sm" variant="outline" onClick={() => setRenaming(null)}>
                                {t("cancel")}
                              </Button>
                            </form>
                          ) : (
                            <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
                              <span className="break-all font-mono text-[13px] font-medium leading-5 text-ink">{tool.alias}</span>
                              {builtIn ? <RunsBadge /> : <Chip>{t("mcpServer")}</Chip>}
                              {builtIn && tool.connectorConfig?.readOnly === true && <Chip>{t("readOnly")}</Chip>}
                              {(tool.approvalTools?.length ?? 0) > 0 && (
                                <Chip tone="warn">{tool.approvalTools?.includes("*") ? t("approvalAllBadge") : t("approvalCountBadge", { n: tool.approvalTools!.length })}</Chip>
                              )}
                            </div>
                          )}
                          <div className="mt-0.5 flex min-w-0 flex-wrap gap-x-1.5 text-[12px] leading-[1.45] text-dim">
                            <span>{tool.label || t("table.custom")}</span>
                            {!answers && tool.toolCount > 0 && (
                              <>
                                <span aria-hidden="true">·</span>
                                <span>{t("table.toolsCount", { n: tool.toolCount })}</span>
                              </>
                            )}
                            {where && (
                              <>
                                <span aria-hidden="true">·</span>
                                <span className="min-w-0 truncate font-mono" title={where}>
                                  {where}
                                </span>
                              </>
                            )}
                            {tool.via && (
                              <>
                                <span aria-hidden="true">·</span>
                                <span className="text-ink" title={`via ${tool.via.machineName} → ${tool.via.routeName} (${tool.via.target})`}>
                                  {t("table.via", { machine: tool.via.machineName, route: tool.via.routeName })}
                                </span>
                              </>
                            )}
                          </div>
                        </div>
                      </div>
                      <div className={`min-w-0 text-[12.5px] leading-5 text-text ${look.auth}`}>
                        {tool.authMode === "oauth" ? (
                          <>
                            {admin ? (
                              <Select value={tool.grantMode ?? "shared"} onChange={(e) => setGrantMode(tool, e.target.value)} className="min-h-[28px] max-w-[220px] py-[2px] text-[12.5px]" aria-label={t("accounts.label")}>
                                <option value="shared">{t("accounts.shared")}</option>
                                <option value="personal">{t("accounts.personal")}</option>
                              </Select>
                            ) : (
                              <div>{tool.grantMode === "personal" ? t("accounts.personal") : t("accounts.shared")}</div>
                            )}
                            {account && (
                              <div className="mt-1 truncate font-mono text-[12px] leading-[1.35] text-dim" title={account}>
                                {account}
                              </div>
                            )}
                            {disconnectable && (
                              <Button variant="link" size="sm" className="mt-1" onClick={() => disconnect(tool)} aria-label={t("disconnectNamed", { account: accountOf(tool) })}>
                                {t("disconnect")}
                              </Button>
                            )}
                          </>
                        ) : secret ? (
                          <span className="flex min-w-0 items-center gap-2">
                            <Pix name="key" scale={1} className="text-accent" />
                            <span className="min-w-0 truncate font-mono text-[12.5px] text-ink" title={secret.name}>
                              {secret.name}
                            </span>
                          </span>
                        ) : (
                          <span className="text-dim">{builtIn ? t("table.connector") : tool.authMode === "none" ? t("table.none") : "—"}</span>
                        )}
                      </div>
                      <div className={`min-w-0 ${look.status}`} title={probingThis ? t("table.probingTitle") : personal ? undefined : tool.statusReason || undefined}>
                        {probingThis ? (
                          <>
                            <div role="status" className="flex items-center gap-2 font-mono text-[12px] leading-5 text-accent">
                              <Lamp tone="busy" live />
                              {t("table.probingShort")}
                            </div>
                            <Rail size="sm" className="mt-1 max-w-[150px]" />
                          </>
                        ) : personal ? (
                          // Each person's own account: how many connected, and the viewer's.
                          <>
                            <div className="flex items-center gap-2 font-mono text-[12px] leading-5 text-text">
                              <Lamp tone={(tool.people ?? 0) > 0 ? "good" : "warn"} />
                              <span className="min-w-0 truncate">{t("accounts.people", { n: tool.people ?? 0 })}</span>
                            </div>
                            {tool.mine?.status === "connected" && tool.mine.account && <div className="mt-0.5 truncate text-[12px] leading-[1.35] text-dim">{t("accounts.mine", { account: tool.mine.account })}</div>}
                            {tool.mine?.status !== "connected" &&
                              (admin ? (
                                <Button size="sm" className="mt-1.5" onClick={() => authorize(tool)}>
                                  {t("accounts.connectMine")}
                                </Button>
                              ) : (
                                <Link href={`/gateways/${env.slug}/connect#accounts`} className="px-link mt-1.5 inline-block text-[12.5px]">
                                  {t("accounts.connectMine")}
                                </Link>
                              ))}
                          </>
                        ) : (
                          <>
                            <div className="flex items-center gap-2 font-mono text-[12px] leading-5 text-text">
                              <Lamp tone={tool.status === "ok" ? "good" : tool.status === "needs_auth" ? "warn" : tool.status === "unreachable" ? "bad" : "off"} />
                              <span className="min-w-0">{tool.status === "ok" ? t("probe.answers", { n: tool.toolCount }) : statusText(tool.status)}</span>
                            </div>
                            {tool.status === "ok" && tool.statusReason && <div className="mt-0.5 text-[12px] leading-[1.35] text-warn">{tool.statusReason}</div>}
                            {admin && tool.authMode === "oauth" && tool.status !== "ok" && (
                              <Button size="sm" className="mt-1.5" onClick={() => authorize(tool)}>
                                {t("table.connect")}
                              </Button>
                            )}
                          </>
                        )}
                      </div>
                      {admin && (
                        <div className={`flex flex-wrap items-center gap-1.5 ${look.actions}`}>
                          <Button
                            variant={approving?.id === tool.id ? "ink" : "outline"}
                            size="sm"
                            disabled={probingThis}
                            onClick={() =>
                              setApproving(
                                approving?.id === tool.id
                                  ? null
                                  : { id: tool.id, tools: [...(tool.approvalTools ?? [])], timeout: tool.approvalTimeoutSeconds ?? 300 },
                              )
                            }
                          >
                            {t("table.approvals")}
                          </Button>
                          <Button variant="outline" size="sm" disabled={probingThis} onClick={() => setRenaming({ id: tool.id, name: tool.alias, label: tool.label ?? "" })}>
                            {t("table.rename")}
                          </Button>
                          <Button variant="outline" size="sm" disabled={probing !== null} onClick={() => probe(tool)}>
                            {probingThis ? t("probing") : t("table.probe")}
                          </Button>
                          <Button variant="outline" size="sm" disabled={probingThis} onClick={() => remove(tool)}>
                            {t("table.remove")}
                          </Button>
                        </div>
                      )}
                      {admin && approving?.id === tool.id && (
                        <div className="col-span-full mt-2 rounded-lg border-[1.5px] border-ink bg-ground p-3" style={PANEL_IN}>
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <span className="text-[13px] font-semibold text-ink">{t("approvalEditorTitle", { name: tool.alias })}</span>
                            <Field label={t("approvalTimeout")} className="w-[180px]">
                              <Select value={String(approving.timeout)} onChange={(e) => setApproving({ ...approving, timeout: Number(e.target.value) })}>
                                <option value="60">1 min</option>
                                <option value="300">5 min</option>
                                <option value="600">10 min</option>
                                <option value="900">15 min</option>
                                <option value="1800">30 min</option>
                              </Select>
                            </Field>
                          </div>
                          <p className="m-0 mt-1 text-[12.5px] leading-[1.45] text-text">{t("approvalEditorHelp")}</p>
                          <div className="mt-2.5 grid gap-2">
                            <Check
                              checked={approving.tools.includes("*")}
                              onChange={(e) => setApproving({ ...approving, tools: e.target.checked ? ["*"] : [] })}
                            >
                              <span className="font-semibold">{t("approvalEveryTool")}</span>
                            </Check>
                            {!approving.tools.includes("*") && tool.toolNames.length > 0 && (
                              <div className="grid max-h-[200px] gap-1.5 overflow-y-auto rounded border border-ink/15 bg-paper p-2.5 sm:grid-cols-2">
                                {tool.toolNames.map((tn) => (
                                  <Check
                                    key={tn}
                                    checked={approving.tools.includes(tn)}
                                    onChange={(e) =>
                                      setApproving({
                                        ...approving,
                                        tools: e.target.checked ? [...approving.tools, tn] : approving.tools.filter((x) => x !== tn),
                                      })
                                    }
                                  >
                                    <span className="font-mono text-[12px]">{tn}</span>
                                  </Check>
                                ))}
                              </div>
                            )}
                          </div>
                          <div className="mt-3 flex flex-wrap items-center gap-2">
                            <Button size="sm" disabled={savingApproval} onClick={() => void saveApprovals(tool)}>
                              {savingApproval ? "…" : t("table.save")}
                            </Button>
                            <Button size="sm" variant="outline" onClick={() => setApproving(null)}>
                              {t("cancel")}
                            </Button>
                          </div>
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            </>
          ) : (
            <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("empty")}</p>
          )}
          {admin && (
            <button type="button" onClick={openCatalogue} className="px-rule flex min-h-[44px] w-full cursor-pointer items-center gap-2 bg-transparent px-3.5 py-2 text-left text-[13px] text-dim hover:bg-ground hover:text-ink focus-visible:outline-offset-[-2px]">
              <span className="grid h-[26px] w-[26px] flex-none place-items-center rounded-md border-[1.5px] border-dashed border-dim bg-ground">
                <Pix name="plus" />
              </span>
              {t("pickOne")}
              <Pix name="arrow" />
            </button>
          )}
        </Panel>
        <ul className="m-0 grid list-none gap-x-6 gap-y-1 rounded-[10px] bg-ground px-3.5 py-2.5 text-[13px] leading-[1.45] text-text" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 250px), 1fr))" }}>
          {NOTES.map((note) => (
            <li key={note} className="flex min-h-[26px] items-center gap-3">
              <span className="grid w-7 flex-none place-items-center text-ink">
                <Pix name={note === "probe" ? "plug" : note === "vault" ? "key" : "eye"} />
              </span>
              <span className="min-w-0">{t(`notes.${note}`)}</span>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
