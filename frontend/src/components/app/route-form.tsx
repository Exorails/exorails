"use client";

import { useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { useId, useState } from "react";
import { api, ApiError } from "@/lib/api";
import type { MachineRoute } from "@/lib/types";
import { Button, Field, Input } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { ErrorLine } from "./gateway-bits";

/**
 * Declares a route on a machine: a name, and the host and port the machine
 * may open. `onAdded` runs before the page refreshes (reload a list, widen
 * an attachment); `autoFocus` puts the cursor in the form when it appears;
 * `primary` makes its button the page's next step.
 */
export function RouteForm({ machineId, autoFocus, primary, onAdded, className = "" }: { machineId: string; autoFocus?: boolean; primary?: boolean; onAdded?: (route: MachineRoute) => Promise<unknown> | void; className?: string }) {
  const t = useTranslations("machines");
  const router = useRouter();
  const toast = useToast();
  const id = useId();
  const [route, setRoute] = useState({ name: "", host: "", port: "" });
  const [err, setErr] = useState<{ msg: string; field?: string } | null>(null);
  const [busy, setBusy] = useState(false);

  const add = async () => {
    setErr(null);
    setBusy(true);
    let added: MachineRoute;
    try {
      added = (await api<{ route: MachineRoute }>(`/v1/machines/${machineId}/routes`, { method: "POST", body: { name: route.name.trim(), host: route.host.trim(), port: Number(route.port) } })).route;
    } catch (e) {
      const ae = e as ApiError;
      setErr({ msg: ae.message, field: ae.field });
      setBusy(false);
      return;
    }
    // The route exists from here on: nothing below may read as a failure.
    try {
      setRoute({ name: "", host: "", port: "" });
      toast(t("routeAdded"), "ok");
      // Ready for the next one: the button it was sent from is now disabled.
      document.getElementById(`${id}-name`)?.focus();
      await onAdded?.(added);
    } catch {
      // The refresh below shows the route whatever happened here.
    } finally {
      router.refresh();
      setBusy(false);
    }
  };

  return (
    <div className={className}>
      {/* Aligned from the top: a hint or an error under one field must not
          push its neighbours' inputs out of the row. */}
      <form
        className="grid items-start gap-2"
        style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 120px), 1fr))" }}
        onSubmit={(e) => {
          e.preventDefault();
          void add();
        }}
      >
        <Field label={t("name")} htmlFor={`${id}-name`} error={err?.field === "name" ? err.msg : null}>
          <Input id={`${id}-name`} mono value={route.name} onChange={(e) => setRoute({ ...route, name: e.target.value })} placeholder="prod-db" autoFocus={autoFocus} />
        </Field>
        <Field label={t("host")} htmlFor={`${id}-host`} error={err?.field === "host" ? err.msg : null} hint={t("hostHint")}>
          <Input id={`${id}-host`} mono value={route.host} onChange={(e) => setRoute({ ...route, host: e.target.value })} placeholder="10.0.0.5" />
        </Field>
        <Field label={t("port")} htmlFor={`${id}-port`} error={err?.field === "port" ? err.msg : null}>
          <Input id={`${id}-port`} mono type="number" value={route.port} onChange={(e) => setRoute({ ...route, port: e.target.value })} placeholder="5432" />
        </Field>
        <div>
          {/* Stands in for the labels above, so the button lands on the
              input row without a magic margin. */}
          <span aria-hidden="true" className="mb-1.5 block text-[13px] font-semibold">
            &nbsp;
          </span>
          <Button type="submit" variant={primary ? "ink" : "outline"} className="min-h-[34px]" disabled={busy || !route.name.trim() || !route.host.trim() || !route.port}>
            {t("addRoute")}
          </Button>
        </div>
      </form>
      {err && !err.field && <ErrorLine className="mt-2">{err.msg}</ErrorLine>}
    </div>
  );
}
