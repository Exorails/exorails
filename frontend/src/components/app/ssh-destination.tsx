"use client";

import { useState } from "react";
import { useTranslations } from "next-intl";
import Link from "next/link";
import type { Machine } from "@/lib/types";
import { Field, Input, Select } from "@/components/ui/primitives";

/** Only destinations already granted to this gateway can be picked. */
export function sshDestinations(machines: Machine[]) {
  return usableMachines(machines).flatMap((machine) =>
    machine.routes
      .filter((r) => machine.routeIds == null || machine.routeIds.includes(r.id))
      .sort((a, b) => Number(b.port === 22) - Number(a.port === 22) || a.name.localeCompare(b.name))
      .map((route) => ({ machine, route })),
  );
}

function usableMachines(machines: Machine[]) {
  return machines.filter((m) => m.status !== "disabled");
}

/**
 * host:port typed for a machine ("10.0.0.5", "10.0.0.5:2222", "[fd00::5]:22",
 * "db.lan"): the SSH host and port, port 22 when none is given; null when it
 * is not an address.
 */
export function parseSSHTarget(raw: string): { host: string; port: number } | null {
  const v = raw.trim();
  if (!v || /\s/.test(v)) return null;
  const v6 = /^\[([0-9a-fA-F:.]+)\](?::(\d{1,5}))?$/.exec(v);
  if (v6) {
    const port = v6[2] ? Number(v6[2]) : 22;
    return port >= 1 && port <= 65535 ? { host: v6[1], port } : null;
  }
  const parts = v.split(":");
  if (parts.length > 2) return null; // bare IPv6: needs [brackets] with a port
  const [host, p] = parts;
  if (!/^[A-Za-z0-9.-]+$/.test(host)) return null;
  const port = p === undefined ? 22 : /^\d{1,5}$/.test(p) ? Number(p) : NaN;
  return port >= 1 && port <= 65535 ? { host, port } : null;
}

/** The value of the Host select that means "another address on this machine". */
const OTHER = "*";

/** host:port for SSH on an address the machine reported (port 22). */
function selfTarget(addr: string): string {
  return `${addr.includes(":") ? `[${addr}]` : addr}:22`;
}

/**
 * Where an SSH connector connects in a private network: a destination
 * declared on one of the gateway's machines, or any other address that a
 * machine reaches (typed here, the route created when the tool is added).
 * Every connected machine is listed, with or without declared destinations.
 */
export function SSHDestination({ machines, slug, privateNetwork, machineId, routeId, target, onChange }: {
  machines: Machine[];
  slug: string;
  privateNetwork: boolean;
  machineId: string;
  routeId: string;
  target: string;
  onChange: (privateNetwork: boolean, machineId: string, routeId: string, target: string) => void;
}) {
  const t = useTranslations("tools.sshDestination");
  const [search, setSearch] = useState("");
  const usable = usableMachines(machines);
  const destinations = sshDestinations(machines);
  const selected = destinations.find((d) => d.machine.id === machineId && d.route.id === routeId);
  const machine = usable.find((m) => m.id === machineId);
  const other = !!machine && !routeId;
  const query = search.trim().toLowerCase();
  const visible = destinations.filter(({ machine, route }) =>
    `${machine.name} ${route.name} ${route.host}:${route.port}`.toLowerCase().includes(query) ||
    (machine.id === machineId && route.id === routeId),
  );
  const own = other && machine ? (machine.addresses ?? []).find((a) => selfTarget(a) === target.trim()) : undefined;
  const value = selected ? `${machineId}/${routeId}` : own ? `${machineId}/@${own}` : other ? `${machineId}/${OTHER}` : "";
  const parsed = other ? parseSSHTarget(target) : null;
  const hint = selected
    ? t(selected.machine.online ? "onlineHint" : "offlineHint", { name: selected.machine.name })
    : other && machine
      ? t(machine.online ? "otherHint" : "offlineHint", { name: machine.name })
      : t("hint");
  return (
    <>
      <Field label={t("label")}>
        <Select aria-label={t("label")} value={privateNetwork ? "private" : "manual"} onChange={(e) => {
          setSearch("");
          onChange(e.target.value === "private", "", "", "");
        }}>
          <option value="manual">{t("manual")}</option>
          <option value="private">{t("private")}</option>
        </Select>
      </Field>
      {privateNetwork && (usable.length === 0 ? (
        <p className="m-0 text-[12.5px] leading-[1.5] text-dim">
          {t("noMachine")} <Link className="px-link" href={`/gateways/${slug}/network`}>{t("manage")}</Link>
        </p>
      ) : (
        <>
          {destinations.length > 6 && (
            <Field label={t("search")}>
              <Input type="search" aria-label={t("search")} value={search} onChange={(e) => setSearch(e.target.value)} />
            </Field>
          )}
          <Field label={t("host")} hint={hint}>
            <Select aria-label={t("host")} value={value} onChange={(e) => {
              const [mid, ...rest] = e.target.value.split("/");
              const rid = rest.join("/");
              if (!mid) return onChange(true, "", "", "");
              if (rid === OTHER) return onChange(true, mid, "", "");
              if (rid.startsWith("@")) return onChange(true, mid, "", selfTarget(rid.slice(1)));
              onChange(true, mid, rid, "");
            }}>
              <option value="">{t("choose")}</option>
              {usable.map((m) => {
                const routes = visible.filter((d) => d.machine.id === m.id);
                return (
                  <optgroup key={m.id} label={`${m.name} · ${t(m.online ? "online" : "offline")}`}>
                    {(m.addresses ?? []).map((a) => (
                      <option key={a} value={`${m.id}/@${a}`}>
                        {t("self", { name: m.hostname || m.name })} · {selfTarget(a)}
                      </option>
                    ))}
                    {routes.map(({ route }) => (
                      <option key={route.id} value={`${m.id}/${route.id}`}>
                        {route.name} · {route.host.includes(":") ? `[${route.host}]` : route.host}:{route.port}
                      </option>
                    ))}
                    <option value={`${m.id}/${OTHER}`}>{t("other", { name: m.name })}</option>
                  </optgroup>
                );
              })}
            </Select>
          </Field>
          {other && machine && !own && (
            <Field label={t("address", { name: machine.name })} hint={target && !parsed ? t("addressInvalid") : t("addressHint")}>
              <Input mono aria-label={t("address", { name: machine.name })} placeholder="192.168.1.20:22" value={target} onChange={(e) => onChange(true, machine.id, "", e.target.value)} />
            </Field>
          )}
          {destinations.length === 0 && !other && !usable.some((m) => (m.addresses ?? []).length > 0) && (
            <p className="m-0 text-[12.5px] leading-[1.5] text-dim">
              {t("empty")} <Link className="px-link" href={`/gateways/${slug}/network`}>{t("manage")}</Link>
            </p>
          )}
          {query && visible.length === 0 && <p role="status" className="m-0 text-[12.5px] leading-[1.5] text-dim">{t("noResults")}</p>}
        </>
      ))}
    </>
  );
}
