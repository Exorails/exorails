"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useRef, useState, type ReactNode } from "react";
import { api, ApiError } from "@/lib/api";
import type { Machine, MachineRoute } from "@/lib/types";
import { CopyButton } from "@/components/ui/copy-button";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Lamp, LinkButton, Panel, PanelHead, Select, ago } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { Check, CloseButton, PANEL_IN, ROW_IN, useFresh } from "./gateway-bits";
import { CALM, FAST, useLive, usePoll } from "./live";
import { RouteForm } from "./route-form";

type Enroll = { id: string; token: string; expiresAt: string; installCommand: string; upCommand: string };
/** What became of an enrolment token: GET …/connect/tokens/:id. */
type EnrollStatus = { status: "pending" | "used" | "expired"; expiresAt: string; machine: Machine | null };

/**
 * Where "Add a machine" stands: the command is shown and the page waits for
 * the machine, the token ran out, or the machine enrolled and the next step
 * is its routes.
 */
type Flow = { step: "wait"; enroll: Enroll; stalled: boolean } | { step: "expired" } | { step: "joined"; machine: Machine; at: number; hurry: boolean };

// After a machine enrols, how long the list is reloaded at the fast pace
// for its tunnel to show.
const HURRY_MS = 90_000;
// Checks that may fail in a row before the page says it cannot reach Exorails.
const STALL_AFTER = 3;

/** A machine's tunnel as a status chip: online, offline or disabled. */
export function MachineDot({ machine }: { machine: Machine }) {
  const t = useTranslations("network.dot");
  if (machine.status === "disabled") {
    return (
      <Chip>
        <Lamp tone="off" />
        {t("disabled")}
      </Chip>
    );
  }
  return machine.online ? (
    <Chip tone="good" live>
      {t("online")}
    </Chip>
  ) : (
    <Chip tone="warn">{t("offline")}</Chip>
  );
}

/** A route as a chip: its name, the pixel arrow, the address it reaches. `off` strikes one the gateway may not use. */
export function RouteChip({ route, off, title, children }: { route: MachineRoute; off?: boolean; title?: string; children?: ReactNode }) {
  return (
    <span title={title} className={`inline-flex min-h-[22px] max-w-full items-center gap-1.5 rounded-[5px] border-[1.5px] px-[7px] font-mono text-[12px] leading-[1.3] ${off ? "border-dashed border-dim text-dim line-through" : "border-ink text-ink"}`}>
      <span className="min-w-0 break-all">{route.name}</span>
      <Pix name="arrow" scale={1} />
      <span className="min-w-0 break-all">
        {route.host}:{route.port}
      </span>
      {off && title && <span className="sr-only">({title})</span>}
      {children}
    </span>
  );
}

/** A command to run on the machine, on the terminal block, with its copy button. */
function Command({ label, hint, command }: { label: string; hint?: string; command: string }) {
  return (
    <div className="min-w-0">
      <div className="mb-1.5 text-[13px] leading-[1.45] text-text">
        <span className="font-semibold text-ink">{label}</span>
        {hint && <> · {hint}</>}
      </div>
      <div className="flex flex-wrap items-start gap-2">
        <pre className="px-term m-0 min-w-0 flex-1 basis-[240px] whitespace-pre-wrap break-all px-3.5 py-2">
          <span aria-hidden="true" className="px-term-prompt select-none">
            ${" "}
          </span>
          {command}
        </pre>
        <CopyButton text={command} />
      </div>
    </div>
  );
}

/** The line that says where the flow stands, led by its lamp. */
function StatusLine({ lamp, strong, children }: { lamp: ReactNode; strong?: boolean; children: ReactNode }) {
  return (
    <p className={`m-0 flex max-w-[90ch] items-baseline gap-2 text-[13.5px] leading-[1.5] ${strong ? "font-medium text-ink" : "text-text"}`}>
      {lamp}
      <span className="min-w-0">{children}</span>
    </p>
  );
}

/** The machine's tunnel just showed: its line flashes once, as a new row does. */
const JOINED_IN = { animation: "xd-flash 1.2s steps(6)" };

/** An hour and minute, "14:32", in the viewer's time zone. */
function clock(iso: string, locale: string): string {
  return new Date(iso).toLocaleTimeString(locale === "fr" ? "fr-FR" : "en-GB", { hour: "2-digit", minute: "2-digit" });
}

/**
 * A gateway's private network: enrol a machine with one command and follow
 * it live until it connects, declare what it may reach, attach a machine the
 * company already has, and choose which of its routes this gateway may use.
 * The lists reload by themselves while the page is open.
 */
export function NetworkPanel({ slug, attached: renderedAttached, all: renderedAll }: { slug: string; attached: Machine[]; all: Machine[] }) {
  const t = useTranslations("network");
  const td = useTranslations("network.dot");
  const locale = useLocale();
  const router = useRouter();
  const toast = useToast();
  const [attached, reloadAttached] = useLive(renderedAttached, () => api<{ machines: Machine[] }>(`/v1/environments/${slug}/machines`).then((r) => r.machines), CALM);
  const [all, reloadAll] = useLive(renderedAll, () => api<{ machines: Machine[] }>("/v1/machines").then((r) => r.machines), CALM);
  const reload = () => Promise.all([reloadAttached(), reloadAll()]);
  const [flow, setFlow] = useState<Flow | null>(null);
  // Tokens replaced in the panel while no machine had used them yet: they
  // still work, so their machine is announced when it comes.
  const [earlier, setEarlier] = useState<string[]>([]);
  const fails = useRef(0);
  const [busy, setBusy] = useState(false);
  const [pick, setPick] = useState("");
  const attachedIds = new Set(attached.map((m) => m.id));
  const available = all.filter((m) => !attachedIds.has(m.id) && m.status !== "disabled");
  // A row drops in only when a refresh brings a machine the list did not have.
  const fresh = useFresh(attached.map((m) => m.id));

  const run = async (fn: () => Promise<unknown>, msg?: string) => {
    setBusy(true);
    try {
      await fn();
      if (msg) toast(msg, "ok");
      void reload();
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setBusy(false);
    }
  };

  const addMachine = async () => {
    setBusy(true);
    try {
      const enroll = await api<Enroll>(`/v1/environments/${slug}/connect/tokens`, { method: "POST" });
      if (flow?.step === "wait") setEarlier((ids) => [...ids, flow.enroll.id]);
      fails.current = 0;
      setFlow({ step: "wait", enroll, stalled: false });
      router.refresh();
    } catch (err) {
      toast((err as ApiError).message, "bad");
    } finally {
      setBusy(false);
    }
  };

  const attach = (id: string, routeIds: string[] | null) => run(() => api(`/v1/environments/${slug}/machines/${id}`, { method: "POST", body: { routeIds } }), t("attached"));
  const detach = (m: Machine) => {
    if (!confirm(t("detachConfirm", { name: m.name }))) return;
    if (flow?.step === "joined" && flow.machine.id === m.id) setFlow(null);
    void run(() => api(`/v1/environments/${slug}/machines/${m.id}`, { method: "DELETE" }), t("detached"));
  };
  // A route declared from this gateway's page is for this gateway: an
  // attachment restricted to some routes is widened to the new one.
  const routeAdded = async (m: Machine, r: MachineRoute) => {
    if (m.routeIds != null) {
      try {
        await api(`/v1/environments/${slug}/machines/${m.id}`, { method: "POST", body: { routeIds: [...m.routeIds, r.id] } });
      } catch (err) {
        toast((err as ApiError).message, "bad");
      }
    }
    await reload();
  };

  // The machine the panel's token enrolled, as the list now has it.
  const joined = flow?.step === "joined" ? (attached.find((m) => m.id === flow.machine.id) ?? flow.machine) : null;
  const waitingFor = flow?.step === "wait" ? flow.enroll.id : null;
  const hurry = flow?.step === "joined" && flow.hurry && !joined?.online;
  const tokenPath = (id: string) => `/v1/environments/${slug}/connect/tokens/${id}`;

  // While the command is shown, ask every couple of seconds what became of
  // its token; once the machine has enrolled, reload the list at that pace
  // until its tunnel shows. Stops with the panel, and while the tab is hidden.
  usePoll(
    async () => {
      if (waitingFor) {
        const mine = (f: Flow | null): f is Extract<Flow, { step: "wait" }> => f?.step === "wait" && f.enroll.id === waitingFor;
        try {
          const res = await api<EnrollStatus>(tokenPath(waitingFor));
          fails.current = 0;
          if (res.status === "used") {
            const machine = res.machine;
            const at = Date.now();
            // Used by a machine deleted since: nothing left to follow.
            setFlow((f) => (mine(f) ? (machine ? { step: "joined", machine, at, hurry: true } : null) : f));
            await reload();
          } else if (res.status === "expired") {
            setFlow((f) => (mine(f) ? { step: "expired" } : f));
          } else {
            setFlow((f) => (mine(f) && f.stalled ? { ...f, stalled: false } : f));
          }
        } catch (err) {
          if ((err as ApiError).status === 404) setFlow((f) => (mine(f) ? { step: "expired" } : f));
          else if (++fails.current >= STALL_AFTER) setFlow((f) => (mine(f) && !f.stalled ? { ...f, stalled: true } : f));
        }
      }
      for (const id of earlier) {
        try {
          const res = await api<EnrollStatus>(tokenPath(id));
          if (res.status === "pending") continue;
          setEarlier((ids) => ids.filter((x) => x !== id));
          if (res.machine) {
            toast(t("otherJoined", { name: res.machine.name }), "ok");
            await reload();
          }
        } catch (err) {
          if ((err as ApiError).status === 404) setEarlier((ids) => ids.filter((x) => x !== id));
        }
      }
      if (hurry && flow?.step === "joined") {
        if (Date.now() - flow.at > HURRY_MS) setFlow((f) => (f?.step === "joined" ? { ...f, hurry: false } : f));
        else await reload();
      }
    },
    FAST,
    !!waitingFor || earlier.length > 0 || !!hurry,
  );

  return (
    <>
      <Panel size="sm" className="mt-5">
        <PanelHead
          title="Exorails Connect"
          className="flex-wrap"
          action={
            <Button size="sm" disabled={busy} onClick={addMachine}>
              <Pix name="plus" />
              {t("addMachine")}
            </Button>
          }
        />
        <div className="px-3.5 py-3">
          <p className="m-0 max-w-[90ch] text-[14px] leading-[1.55] text-text" style={{ textWrap: "pretty" }}>
            {t.rich("intro", { b: (c) => <strong className="font-semibold text-ink">{c}</strong> })}
          </p>
          <p className="m-0 mt-2.5 flex items-start gap-2 text-[12.5px] leading-[1.5] text-dim">
            <Pix name="term" scale={1} className="mt-[5px]" />
            <span className="min-w-0">{t("linuxOnly")}</span>
          </p>
        </div>
      </Panel>

      {flow && (
        <Panel size="sm" lift="blue" className="mt-4" style={PANEL_IN}>
          <PanelHead title={flow.step === "joined" ? t("joinedTitle") : t("tokenOnce")} action={<CloseButton label={t("closePanel")} onClick={() => setFlow(null)} />} />
          {/* The status line is one element through every step, so a screen
              reader hears the page change when the machine connects. */}
          <div className="grid min-w-0 gap-3.5 p-3.5">
            {flow.step === "wait" && <Command key="command" label={t("runThis")} hint={t("runThisHint")} command={flow.enroll.installCommand} />}
            <div key="status" role="status" className="-mx-1.5 min-w-0 rounded-[6px] px-1.5 py-1" style={joined?.online ? JOINED_IN : undefined}>
              {flow.step === "wait" && (
                <StatusLine lamp={<Lamp tone={flow.stalled ? "warn" : "busy"} live={!flow.stalled} />} strong>
                  {flow.stalled ? t("stalled") : t("waiting")}
                </StatusLine>
              )}
              {flow.step === "expired" && <StatusLine lamp={<Lamp tone="warn" />}>{t("expired")}</StatusLine>}
              {joined && (
                <>
                  <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
                    {joined.online && <Pix name="check" className="text-good" />}
                    <span className="min-w-0 break-all font-display text-[17px] font-bold leading-[22px] tracking-[-0.02em] text-ink">{joined.name}</span>
                    <MachineDot machine={joined} />
                    <span className="font-mono text-[12px] leading-[22px] text-dim">
                      {joined.os}/{joined.arch} · v{joined.version || "?"}
                    </span>
                  </div>
                  <p className="m-0 mt-1.5 max-w-[90ch] text-[14px] leading-[1.55] text-text">
                    {t.rich(joined.online ? "joined" : "joinedStarting", {
                      name: joined.name,
                      b: (c) => <strong className="font-semibold text-ink">{c}</strong>,
                      code: (c) => <code className="break-all font-mono text-[12.5px] text-ink">{c}</code>,
                    })}
                  </p>
                </>
              )}
            </div>
            {flow.step === "wait" && (
              <div key="already" className="px-rule min-w-0 pt-3">
                <div className="text-[12.5px] leading-[1.5] text-dim">{t("already")}</div>
                <div className="mt-1.5 flex flex-wrap items-start gap-2">
                  <code className="min-w-0 flex-1 basis-[240px] break-all rounded-[6px] border-[1.5px] border-dashed border-dim px-2.5 py-[3px] font-mono text-[12px] leading-[1.45] text-text">{flow.enroll.upCommand}</code>
                  <CopyButton text={flow.enroll.upCommand} size="sm" />
                </div>
              </div>
            )}
            {flow.step === "wait" && (
              <p key="note" className="m-0 max-w-[90ch] text-[12.5px] leading-[1.5] text-dim">
                {t("tokenNote", { time: clock(flow.enroll.expiresAt, locale) })}
              </p>
            )}
            {flow.step === "expired" && (
              <div key="again">
                <Button disabled={busy} onClick={addMachine}>
                  {t("newToken")}
                </Button>
              </div>
            )}
            {joined && (
              <div key="routes" className="px-rule min-w-0 pt-3.5">
                <h3 className="m-0 text-[14px] font-semibold leading-[1.4] text-ink">{joined.routes.length === 0 ? t("nextRoute") : t("routesTitle")}</h3>
                <p className="m-0 mt-1 max-w-[90ch] text-[13px] leading-[1.5] text-text">
                  {joined.routes.length === 0
                    ? t("whyRoute", { name: joined.name })
                    : t.rich("routesReady", {
                        n: joined.routes.length,
                        name: joined.name,
                        link: (c) => (
                          <Link href={`/gateways/${slug}/tools`} className="px-link">
                            {c}
                          </Link>
                        ),
                      })}
                </p>
                {joined.routes.length > 0 && (
                  <div className="mt-2.5 flex flex-wrap gap-1.5">
                    {joined.routes.map((r) => {
                      const allowed = joined.routeIds == null || joined.routeIds.includes(r.id);
                      return <RouteChip key={r.id} route={r} off={!allowed} title={allowed ? t("reachable") : t("notAllowed")} />;
                    })}
                  </div>
                )}
                <RouteForm className="mt-3" machineId={joined.id} autoFocus primary={joined.routes.length === 0} onAdded={(r) => routeAdded(joined, r)} />
                <div className="mt-3.5 flex flex-wrap items-center gap-2.5">
                  {joined.routes.length > 0 && (
                    <LinkButton href={`/gateways/${slug}/tools`} arrow>
                      {t("addTool")}
                    </LinkButton>
                  )}
                  <Button variant="outline" onClick={() => setFlow(null)}>
                    {t("done")}
                  </Button>
                </div>
              </div>
            )}
          </div>
        </Panel>
      )}

      <Panel size="sm" className="mt-[22px]">
        <PanelHead title={t("attachedTitle")} count={attached.length} />
        {available.length > 0 && (
          <form
            className="flex flex-wrap items-center gap-2 border-b-[1.5px] border-dashed border-[color:var(--dash)] px-3.5 py-2.5"
            onSubmit={(e) => {
              e.preventDefault();
              if (pick) void attach(pick, null);
            }}
          >
            <Select aria-label={t("attachExisting")} value={pick} onChange={(e) => setPick(e.target.value)} className="min-w-[200px] max-w-[340px] flex-1">
              <option value="">{t("attachExisting")}</option>
              {available.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.name} · {m.online ? td("online") : td("offline")}
                </option>
              ))}
            </Select>
            <Button type="submit" variant="outline" disabled={!pick || busy} className="min-h-[34px]">
              {t("attach")}
            </Button>
          </form>
        )}
        {attached.length === 0 ? (
          <p className="m-0 px-3.5 py-4 text-[14px] leading-[1.5] text-dim">{t("empty")}</p>
        ) : (
          <ul className="m-0 list-none overflow-hidden p-0">
            {attached.map((m, i) => (
              <AttachedMachine key={m.id} m={m} busy={busy} locale={locale} first={i === 0} fresh={fresh.has(m.id)} onRoutes={(ids) => attach(m.id, ids)} onRouteAdded={(r) => routeAdded(m, r)} onDetach={() => detach(m)} />
            ))}
          </ul>
        )}
      </Panel>
    </>
  );
}

function AttachedMachine({ m, busy, locale, first, fresh, onRoutes, onRouteAdded, onDetach }: { m: Machine; busy: boolean; locale: string; first: boolean; fresh: boolean; onRoutes: (ids: string[] | null) => void; onRouteAdded: (r: MachineRoute) => Promise<void>; onDetach: () => void }) {
  const t = useTranslations("network");
  const [editing, setEditing] = useState(false);
  const [adding, setAdding] = useState(false);
  const [picked, setPicked] = useState<Set<string>>(new Set(m.routeIds ?? m.routes.map((r) => r.id)));
  const allAllowed = m.routeIds == null;
  return (
    <li className={`grid gap-x-4 gap-y-2.5 px-3.5 py-3 min-[1000px]:grid-cols-[minmax(0,1.1fr)_minmax(0,2fr)_auto] ${first ? "" : "px-rule"}`} style={fresh ? ROW_IN : undefined}>
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
          <span className="min-w-0 break-all text-[14px] font-semibold leading-5 text-ink">{m.name}</span>
          <MachineDot machine={m} />
        </div>
        <div className="mt-1 font-mono text-[12px] leading-[1.45] text-dim" suppressHydrationWarning>
          {m.os}/{m.arch} · v{m.version || "?"} · {t("seen", { ago: ago(m.lastSeenAt, locale) })}
        </div>
      </div>
      <div className="min-w-0">
        {m.routes.length === 0 ? (
          <span className="text-[13px] leading-[1.5] text-dim">
            {t("noRoute")}{" "}
            {!adding && (
              <Button variant="link" onClick={() => setAdding(true)}>
                {t("addRoutes")}
              </Button>
            )}
          </span>
        ) : !editing ? (
          <div className="flex flex-wrap items-center gap-1.5">
            {m.routes.map((r) => {
              const allowed = allAllowed || (m.routeIds ?? []).includes(r.id);
              return <RouteChip key={r.id} route={r} off={!allowed} title={allowed ? t("reachable") : t("notAllowed")} />;
            })}
            <Button
              variant="link"
              size="sm"
              className="ml-1"
              onClick={() => {
                // From the routes as they are now: the list may have gained one since.
                setPicked(new Set(m.routeIds ?? m.routes.map((r) => r.id)));
                setEditing(true);
              }}
            >
              {allAllowed ? t("restrict") : t("editRoutes")}
            </Button>
            {!adding && (
              <Button variant="link" size="sm" className="ml-1" onClick={() => setAdding(true)}>
                {t("addRoute")}
              </Button>
            )}
          </div>
        ) : (
          <div className="grid gap-2">
            {m.routes.map((r) => (
              <Check
                key={r.id}
                checked={picked.has(r.id)}
                onChange={(e) => {
                  const next = new Set(picked);
                  if (e.target.checked) next.add(r.id);
                  else next.delete(r.id);
                  setPicked(next);
                }}
              >
                <span className="break-all font-mono text-[12.5px]">
                  {r.name} → {r.host}:{r.port}
                </span>
              </Check>
            ))}
            <div className="mt-1 flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                disabled={busy}
                onClick={() => {
                  onRoutes(picked.size === m.routes.length ? null : Array.from(picked));
                  setEditing(false);
                }}
              >
                {t("save")}
              </Button>
              <Button variant="outline" size="sm" onClick={() => setEditing(false)}>
                {t("cancel")}
              </Button>
            </div>
          </div>
        )}
        {adding && !editing && (
          <div className="mt-2.5">
            <RouteForm
              machineId={m.id}
              autoFocus
              onAdded={async (r) => {
                await onRouteAdded(r);
                setAdding(false);
              }}
            />
            <Button variant="link" size="sm" className="mt-2" onClick={() => setAdding(false)}>
              {t("cancel")}
            </Button>
          </div>
        )}
      </div>
      <div className="flex items-start min-[1000px]:justify-end">
        <Button variant="outline" size="sm" disabled={busy} onClick={onDetach}>
          {t("detach")}
        </Button>
      </div>
    </li>
  );
}
