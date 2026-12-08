"use client";

import { useState } from "react";
import { CopyButton } from "@/components/ui/copy-button";
import { Button, Chip, Field, Input, Lamp, Select, ago } from "@/components/ui/primitives";
import {
  fmtBytes,
  type AdminBrowserProfile,
  type AdminBrowserSession,
  type AdminBrowserWorker,
} from "@/lib/browser";
import { short } from "@/lib/format";
import { Blank, Cell, CUT, DANGER, Grid, LEAD, Row } from "./bits";
import { useAdmin } from "./shell";

/** Worker pool management: add a browserd server, drain/resume, disable/enable, remove. */
export function BrowserWorkersAdmin({
  workers,
  jwtPublicKey,
}: {
  workers: AdminBrowserWorker[];
  jwtPublicKey?: string;
}) {
  const { call, ask } = useAdmin();
  const [adding, setAdding] = useState(false);
  const [showGuide, setShowGuide] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);

  const [name, setName] = useState("");
  const [region, setRegion] = useState("eu");
  const [controlUrl, setControlUrl] = useState("");
  const [viewerUrl, setViewerUrl] = useState("");
  const [controlSecret, setControlSecret] = useState("");
  const [maxSessions, setMaxSessions] = useState("16");

  const cols = "minmax(0,1.05fr) minmax(0,1.6fr) minmax(0,.75fr) minmax(0,.75fr) minmax(0,.75fr) 210px";

  const submitAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy("add");
    try {
      const res = await call<{ worker: AdminBrowserWorker }>(
        "/v1/admin/browsers/workers",
        {
          method: "POST",
          body: {
            name: name.trim(),
            region,
            controlUrl: controlUrl.trim(),
            viewerUrl: viewerUrl.trim(),
            controlSecret: controlSecret.trim(),
            maxSessions: Math.max(1, parseInt(maxSessions, 10) || 16),
          },
        },
        `Worker ${name.trim()} added.`,
      );
      if (res) {
        setName("");
        setControlUrl("");
        setViewerUrl("");
        setControlSecret("");
        setMaxSessions("16");
        setAdding(false);
      }
    } finally {
      setBusy(null);
    }
  };

  const patchWorker = async (w: AdminBrowserWorker, body: Record<string, unknown>, msg: string) => {
    setBusy(w.id);
    try {
      await call(`/v1/admin/browsers/workers/${w.id}`, { method: "PATCH", body }, msg);
    } finally {
      setBusy(null);
    }
  };

  const removeWorker = async (w: AdminBrowserWorker) => {
    const ok = await ask({
      title: "Remove browser worker",
      body: `Remove ${w.name} (${w.controlUrl}) from the scheduling pool? Saved encrypted archives on S3 are kept.`,
      label: `Type ${w.name} to confirm`,
      placeholder: w.name,
      expect: w.name,
      confirm: "Remove worker",
      danger: true,
      mono: true,
    });
    if (!ok) return;
    setBusy(w.id);
    try {
      await call(`/v1/admin/browsers/workers/${w.id}`, { method: "DELETE" }, `Worker ${w.name} removed.`);
    } finally {
      setBusy(null);
    }
  };

  return (
    <div>
      <div className="px-rule flex flex-wrap items-center justify-between gap-2 bg-ground px-3.5 py-2.5">
        <div className="text-[12.5px] text-dim">
          New browser sessions are placed on the least-loaded healthy server; hibernated profiles live on S3 and wake on any server.
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" onClick={() => setShowGuide((v) => !v)}>
            {showGuide ? "Hide server setup" : "Server setup guide"}
          </Button>
          <Button variant="ink" size="sm" onClick={() => setAdding((v) => !v)}>
            {adding ? "Cancel" : "+ Add server"}
          </Button>
        </div>
      </div>

      {showGuide && (
        <div className="px-rule grid gap-3 bg-paper px-3.5 py-3 text-[12.5px] text-text">
          <div className="font-semibold text-ink">Scale out in 1 minute on any Docker VPS (Ubuntu/Debian)</div>
          {jwtPublicKey && (
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-[12px] text-dim">BROWSERD_JWT_PUBKEY=</span>
              <code className="max-w-full break-all rounded-[4px] border border-ink/20 bg-ground px-1.5 py-0.5 font-mono text-[12px]">
                {jwtPublicKey}
              </code>
              <CopyButton text={jwtPublicKey} label="Copy key" />
            </div>
          )}
          <pre className="px-term m-0 overflow-x-auto whitespace-pre-wrap px-3 py-2 text-[11.5px]">
{`# 1. Build the Chromium sandbox image & install browserd on the new server
docker build -t exorails-browser:prod deploy/browser
# 2. Point browserd to the shared OVH S3 bucket (exorails-backups-5cf9e9, prefix browser-profiles/)
#    with BROWSERD_JWT_PUBKEY above and a fresh 32-byte BROWSERD_CONTROL_SECRET
# 3. Expose viewer (:8092) and control (:8091) over HTTPS (Caddy or Cloudflare Tunnel)
# 4. Click "+ Add server" above with the Control URL, Viewer URL, and secret`}
          </pre>
        </div>
      )}

      {adding && (
        <form onSubmit={submitAdd} className="px-rule grid gap-3 bg-paper px-3.5 py-3.5">
          <div className="grid gap-3 md:grid-cols-3">
            <Field htmlFor="bw-name" label="Server name">
              <Input
                id="bw-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="ovh-gra-01"
                required
              />
            </Field>
            <Field htmlFor="bw-region" label="Region">
              <Select id="bw-region" value={region} onChange={(e) => setRegion(e.target.value)}>
                <option value="eu">eu (Europe)</option>
                <option value="ca">ca (Canada)</option>
                <option value="us">us (United States)</option>
              </Select>
            </Field>
            <Field htmlFor="bw-max" label="Max concurrent browsers">
              <Input
                id="bw-max"
                type="number"
                min={1}
                max={256}
                value={maxSessions}
                onChange={(e) => setMaxSessions(e.target.value)}
                required
              />
            </Field>
          </div>
          <div className="grid gap-3 md:grid-cols-2">
            <Field htmlFor="bw-ctrl" label="Control API URL" hint="Private or tunneled HTTPS URL reaching browserd :8091">
              <Input
                id="bw-ctrl"
                type="url"
                value={controlUrl}
                onChange={(e) => setControlUrl(e.target.value)}
                placeholder="https://browser-ctrl-ovh1.exorails.net"
                required
              />
            </Field>
            <Field htmlFor="bw-view" label="Public Viewer URL" hint="Dedicated browser origin reaching browserd :8092">
              <Input
                id="bw-view"
                type="url"
                value={viewerUrl}
                onChange={(e) => setViewerUrl(e.target.value)}
                placeholder="https://browser-ovh1.exorails.net"
                required
              />
            </Field>
          </div>
          <Field htmlFor="bw-secret" label="Control Bearer secret (write-only)" hint="Stored encrypted in Exorails Vault and never shown again.">
            <Input
              id="bw-secret"
              type="password"
              value={controlSecret}
              onChange={(e) => setControlSecret(e.target.value)}
              placeholder="At least 16 random characters"
              minLength={16}
              autoComplete="new-password"
              required
            />
          </Field>
          <div className="flex items-center gap-2">
            <Button type="submit" variant="accent" size="sm" disabled={busy !== null}>
              {busy === "add" ? "Connecting…" : "Add & verify server"}
            </Button>
            <Button variant="outline" size="sm" onClick={() => setAdding(false)}>
              Cancel
            </Button>
          </div>
        </form>
      )}

      {workers.length === 0 ? (
        <Blank>No browser worker servers registered yet. Click &ldquo;+ Add server&rdquo; to attach one.</Blank>
      ) : (
        <Grid
          cols={cols}
          header={["Server", "Endpoints", "Health", "Load", "State", { label: "Actions", hidden: true }]}
          minWidth={960}
          label="Browser worker pool"
          ruled
        >
          {workers.map((w) => (
            <Row key={w.id} cols={cols}>
              <Cell clip>
                <div className={LEAD}>{w.name}</div>
                <div className="font-mono text-[12px] text-dim">
                  {w.region} · {w.fromEnv ? "env" : short(w.id)}
                </div>
              </Cell>
              <Cell clip>
                <div className={`font-mono text-[12px] text-ink ${CUT}`} title={w.viewerUrl}>
                  viewer: {w.viewerUrl}
                </div>
                <div className={`font-mono text-[11.5px] text-dim ${CUT}`} title={w.controlUrl}>
                  ctrl: {w.controlUrl}
                </div>
              </Cell>
              <Cell clip>
                {w.healthy ? (
                  <Chip tone="good" live>
                    Healthy
                  </Chip>
                ) : (
                  <span title={w.error || "Unreachable"}>
                    <Chip tone="bad">Offline</Chip>
                  </span>
                )}
              </Cell>
              <Cell mono>
                {w.activeSessions} / {w.maxSessions}
              </Cell>
              <Cell>
                {!w.enabled ? (
                  <Chip>
                    <Lamp tone="off" />
                    Disabled
                  </Chip>
                ) : w.draining ? (
                  <Chip tone="warn">Draining</Chip>
                ) : (
                  <Chip tone="blue">Active</Chip>
                )}
              </Cell>
              <Cell className="flex items-center justify-end gap-1.5">
                {!w.fromEnv && (
                  <>
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy !== null}
                      onClick={() =>
                        patchWorker(
                          w,
                          { draining: !w.draining },
                          w.draining ? `${w.name} accepting new sessions.` : `${w.name} draining (no new sessions).`,
                        )
                      }
                    >
                      {w.draining ? "Resume" : "Drain"}
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy !== null}
                      onClick={() =>
                        patchWorker(
                          w,
                          { enabled: !w.enabled },
                          w.enabled ? `${w.name} disabled.` : `${w.name} enabled.`,
                        )
                      }
                    >
                      {w.enabled ? "Off" : "On"}
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      className={DANGER}
                      disabled={busy !== null}
                      onClick={() => removeWorker(w)}
                    >
                      Remove
                    </Button>
                  </>
                )}
              </Cell>
            </Row>
          ))}
        </Grid>
      )}
    </div>
  );
}

export function BrowsersAdmin({
  profiles,
  activeSessions,
}: {
  profiles: AdminBrowserProfile[];
  activeSessions: AdminBrowserSession[];
}) {
  const { call, ask } = useAdmin();
  const [busy, setBusy] = useState<string | null>(null);

  const liveById = new Map(activeSessions.map((s) => [s.profileId, s]));
  const cols = "minmax(0,1.25fr) minmax(0,1.1fr) minmax(0,.85fr) minmax(0,.95fr) minmax(0,.75fr) minmax(0,.85fr) 168px";

  const doHibernate = async (p: AdminBrowserProfile) => {
    setBusy(p.id + ":sleep");
    try {
      await call(`/v1/admin/browsers/${p.id}/hibernate`, { method: "POST" }, `Browser ${short(p.id)} put to sleep.`);
    } finally {
      setBusy(null);
    }
  };

  const doReset = async (p: AdminBrowserProfile) => {
    const ok = await ask({
      title: "Reset isolated browser",
      body: `This kills any active Chromium container and permanently deletes the encrypted profile archive for ${p.orgName} / ${p.envName} (${p.userEmail ?? "shared"}).`,
      label: `Type ${short(p.id)} to confirm`,
      placeholder: short(p.id),
      expect: short(p.id),
      confirm: "Reset browser",
      danger: true,
      mono: true,
    });
    if (!ok) return;
    setBusy(p.id + ":reset");
    try {
      await call(`/v1/admin/browsers/${p.id}/reset`, { method: "POST" }, `Browser ${short(p.id)} wiped.`);
    } finally {
      setBusy(null);
    }
  };

  if (profiles.length === 0) {
    return <Blank>No isolated browser profiles created yet.</Blank>;
  }

  return (
    <Grid
      cols={cols}
      header={["Gateway / Profile", "Owner / Org", "Mode", "Status", "Archive", "Last active", { label: "Actions", hidden: true }]}
      minWidth={980}
      label="Browser profiles"
      ruled
    >
      {profiles.map((p) => {
        const live = liveById.get(p.id);
        const running = Boolean(live);
        return (
          <Row key={p.id} cols={cols}>
            <Cell clip>
              <div className={LEAD}>{p.envName}</div>
              <div className={`font-mono text-[12px] text-dim ${CUT}`}>
                {short(p.id)} · /{p.envSlug}
              </div>
            </Cell>
            <Cell clip>
              <div className={LEAD}>{p.orgName}</div>
              <div className={`text-[12px] text-dim ${CUT}`}>{p.userEmail ?? "Shared team browser"}</div>
            </Cell>
            <Cell>
              <Chip tone={p.mode === "shared" ? "blue" : "ink"}>{p.mode}</Chip>
            </Cell>
            <Cell clip>
              {live?.humanActive ? (
                <Chip tone="blue" live>
                  Human live
                </Chip>
              ) : running ? (
                <Chip tone="good" live>
                  Running · {Math.max(1, Math.round((live?.activeSeconds ?? 0) / 60))}m
                </Chip>
              ) : (
                <Chip>
                  <Lamp tone="off" />
                  Sleeping
                </Chip>
              )}
              {live?.workerName && (
                <div className="mt-0.5 font-mono text-[11px] text-dim">on {live.workerName}</div>
              )}
              {live?.currentUrl && (
                <div className={`mt-0.5 font-mono text-[11.5px] text-dim ${CUT}`} title={live.currentUrl}>
                  {live.currentUrl}
                </div>
              )}
            </Cell>
            <Cell mono>{fmtBytes(p.archiveBytes)}</Cell>
            <Cell className="text-[12.5px] text-dim">
              {p.lastActiveAt ? ago(p.lastActiveAt, "en") : "—"}
            </Cell>
            <Cell className="flex items-center justify-end gap-1.5">
              <Button
                variant="outline"
                size="sm"
                disabled={!running || busy !== null}
                onClick={() => doHibernate(p)}
              >
                {busy === p.id + ":sleep" ? "…" : "Sleep"}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className={DANGER}
                disabled={busy !== null}
                onClick={() => doReset(p)}
              >
                {busy === p.id + ":reset" ? "…" : "Reset"}
              </Button>
            </Cell>
          </Row>
        );
      })}
    </Grid>
  );
}
