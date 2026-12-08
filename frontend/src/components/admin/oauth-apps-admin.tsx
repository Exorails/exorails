"use client";

import { useState } from "react";
import type { OAuthApp } from "@/lib/types";
import { Blank, Cell, DANGER, Grid, Line, Lines, Row, Section, State, Toolbar } from "./bits";
import { useAdmin } from "./shell";
import { PANEL_IN } from "@/components/app/gateway-bits";
import { CopyButton } from "@/components/ui/copy-button";
import { Button, Field, Input, Secret, Select, Textarea, ago } from "@/components/ui/primitives";

type Form = { id: string; name: string; issuer: string; clientId: string; clientSecret: string; tokenAuth: string; scopes: string; notes: string };
type Discovery = { issuer: string; authorizationEndpoint: string; tokenEndpoint: string; dcr: boolean; cimd: boolean; tokenAuth: string; tokenAuthMethods: string[] | null; scopes: string[] | null; needsApp: boolean; app?: OAuthApp };

const blank: Form = { id: "", name: "", issuer: "", clientId: "", clientSecret: "", tokenAuth: "post", scopes: "", notes: "" };

/** Providers verified to need a pre-registered app (no dynamic registration) or self-hosted BYO OAuth credentials. */
const presets: { name: string; issuer: string; tokenAuth: string; scopes: string; notes: string }[] = [
  { name: "Google Workspace", issuer: "https://accounts.google.com", tokenAuth: "post", scopes: "openid email profile https://www.googleapis.com/auth/gmail.readonly https://www.googleapis.com/auth/calendar.readonly https://www.googleapis.com/auth/drive.readonly", notes: "Google Cloud Console → APIs & Services → Credentials → OAuth 2.0 Web Client. Add the Redirect URI above. Tip: for email without Google OAuth verification, use the built-in Email (IMAP / SMTP) connector with a Gmail App Password." },
  { name: "Microsoft Entra", issuer: "https://login.microsoftonline.com/common/v2.0", tokenAuth: "post", scopes: "openid email profile offline_access Mail.Read Calendars.Read Files.Read.All", notes: "Microsoft Entra admin center → App registrations → New registration (Web redirect URI = Redirect URI above). Create a client secret under Certificates & secrets." },
  { name: "GitHub", issuer: "https://github.com/login/oauth", tokenAuth: "post", scopes: "repo read:org read:user", notes: "GitHub App or OAuth App (Settings → Developer settings). Callback URL = Redirect URI above." },
  { name: "Slack", issuer: "https://mcp.slack.com", tokenAuth: "post", scopes: "channels:read chat:write search:read.public users:read", notes: "Slack app with user token scopes; must be Marketplace-listed or internal to the workspace." },
  { name: "Salesforce", issuer: "https://login.salesforce.com", tokenAuth: "post", scopes: "api refresh_token offline_access", notes: "Salesforce Connected App or External Client App. One app serves every org's My Domain." },
  { name: "HubSpot", issuer: "https://mcp.hubspot.com", tokenAuth: "post", scopes: "", notes: "User-level app from a HubSpot developer account." },
  { name: "Box", issuer: "https://api.box.com", tokenAuth: "post", scopes: "root_readwrite ai.readwrite", notes: "Integration credentials generated in the Box Admin Console (MCP server)." },
];

export function OAuthAppsAdmin({ apps, redirectUri, clientMetadataUrl }: { apps: OAuthApp[]; redirectUri: string; clientMetadataUrl: string }) {
  const { call, toast } = useAdmin();
  const [form, setForm] = useState<Form | null>(null);
  const [probeUrl, setProbeUrl] = useState("");
  const [disc, setDisc] = useState<Discovery | null>(null);
  const cols = "minmax(0,1.1fr) minmax(0,1.6fr) minmax(0,1.2fr) 76px minmax(0,.7fr) 118px";

  const discover = async () => {
    setDisc(null);
    const res = await call<Discovery>("/v1/admin/oauth-apps/discover", { method: "POST", body: { url: probeUrl } });
    if (res) setDisc(res);
  };

  return (
    <div className="grid gap-4">
      <div className="grid items-start gap-4 lg:grid-cols-2">
        <Section title="Declare at the provider">
          <Lines>
            <Line actions={<CopyButton text={redirectUri} label="Copy" copiedLabel="Copied" size="sm" />}>
              <span className="mr-2 text-dim">Redirect URI</span>
              <code className="font-mono text-[12.5px]" title={redirectUri}>
                {redirectUri}
              </code>
            </Line>
            <Line>
              <span className="mr-2 text-dim">Client metadata (CIMD)</span>
              <code className="font-mono text-[12.5px]" title={clientMetadataUrl}>
                {clientMetadataUrl}
              </code>
            </Line>
          </Lines>
          <p className="px-rule m-0 px-3.5 py-3 text-[13px] leading-[1.5] text-text">
            Most remote MCP providers register Exorails automatically (dynamic client registration or the metadata document above). Built-in SaaS connectors (Google Workspace, Microsoft 365, Salesforce) and providers without DCR (GitHub, Slack, HubSpot, Box) use an app declared here. Tip: for email without creating a Google Cloud app, use the built-in <strong>Email (IMAP / SMTP)</strong> connector with an App Password.
          </p>
        </Section>

        <Section title="Check a provider">
          <form
            className="flex flex-wrap items-end gap-2.5 px-3.5 py-3.5"
            onSubmit={(e) => {
              e.preventDefault();
              void discover();
            }}
          >
            <Field label="MCP endpoint" htmlFor="oauth-probe" className="min-w-0 flex-1 basis-[240px]">
              <Input id="oauth-probe" mono value={probeUrl} onChange={(e) => setProbeUrl(e.target.value)} placeholder="https://api.githubcopilot.com/mcp/" />
            </Field>
            <Button type="submit" variant="outline" className="min-h-[34px]">
              Discover
            </Button>
          </form>
          {disc && (
            <div className="px-rule" style={PANEL_IN}>
              <Lines>
                <Line right={<span className="text-[12.5px] text-ink">{disc.issuer}</span>}>
                  <span className="text-dim">Issuer</span>
                </Line>
                <Line actions={<State value={disc.dcr ? "yes" : "no"} tone={disc.dcr ? "good" : "warn"} />}>
                  <span className="text-dim">Dynamic registration</span>
                </Line>
                <Line actions={<State value={disc.cimd ? "yes" : "no"} tone={disc.cimd ? "good" : "warn"} />}>
                  <span className="text-dim">Client metadata document</span>
                </Line>
                <Line right={<span className="text-[12.5px] text-ink">{disc.tokenAuthMethods?.join(", ") || disc.tokenAuth}</span>}>
                  <span className="text-dim">Token auth</span>
                </Line>
              </Lines>
              <div className="px-rule grid justify-items-start gap-2.5 px-3.5 py-3 text-[13px] leading-[1.5]">
                {disc.needsApp ? (
                  <span className="flex items-baseline gap-2 font-medium text-warn">
                    <span className="px-lamp px-lamp-warn" aria-hidden="true" />
                    <span>This provider needs a pre-registered app{disc.app ? ` — configured: ${disc.app.name}` : ""}.</span>
                  </span>
                ) : (
                  <span className="text-text">No app needed: Exorails registers itself.</span>
                )}
                {disc.needsApp && !disc.app && (
                  <Button variant="outline" size="sm" onClick={() => setForm({ ...blank, issuer: disc.issuer, tokenAuth: disc.tokenAuth, scopes: (disc.scopes ?? []).join(" ") })}>
                    Create the app entry
                  </Button>
                )}
              </div>
            </div>
          )}
        </Section>
      </div>

      <Section title="Apps" count={apps.length}>
        <Toolbar>
          <Button size="sm" onClick={() => setForm({ ...blank })}>
            New app
          </Button>
          <span className="text-[12.5px] text-dim">Presets:</span>
          {presets.map((p) => (
            <Button key={p.name} variant="outline" size="sm" onClick={() => setForm({ ...blank, name: p.name, issuer: p.issuer, tokenAuth: p.tokenAuth, scopes: p.scopes, notes: p.notes })}>
              {p.name}
            </Button>
          ))}
        </Toolbar>

        {form && (
          <form
            className="border-t-[1.5px] border-ink"
            style={PANEL_IN}
            onSubmit={async (e) => {
              e.preventDefault();
              const res = await call(form.id ? `/v1/admin/oauth-apps/${form.id}` : "/v1/admin/oauth-apps", { method: form.id ? "PATCH" : "POST", body: form }, "OAuth app saved");
              if (res) setForm(null);
            }}
          >
            <div className="grid gap-x-3 gap-y-3.5 px-3.5 py-3.5" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 240px), 1fr))" }}>
              <Field label="Name" htmlFor="oauth-name">
                <Input id="oauth-name" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="GitHub" />
              </Field>
              <Field label="Issuer (authorization server)" htmlFor="oauth-issuer" hint="From Discover, or the provider's metadata.">
                <Input id="oauth-issuer" mono value={form.issuer} onChange={(e) => setForm({ ...form, issuer: e.target.value })} placeholder="https://github.com/login/oauth" />
              </Field>
              <Field label="Client id" htmlFor="oauth-client-id">
                <Input id="oauth-client-id" mono value={form.clientId} onChange={(e) => setForm({ ...form, clientId: e.target.value })} />
              </Field>
              <Field label="Client secret" htmlFor="oauth-client-secret" hint={form.id ? "Leave empty to keep the stored secret." : "Sealed under the system key. Never shown again."}>
                <Input id="oauth-client-secret" mono type="password" autoComplete="off" value={form.clientSecret} onChange={(e) => setForm({ ...form, clientSecret: e.target.value })} />
              </Field>
              <Field label="Token endpoint auth" htmlFor="oauth-token-auth">
                <Select id="oauth-token-auth" value={form.tokenAuth} onChange={(e) => setForm({ ...form, tokenAuth: e.target.value })}>
                  <option value="post">client_secret_post</option>
                  <option value="basic">client_secret_basic</option>
                  <option value="none">none (public client)</option>
                </Select>
              </Field>
              <Field label="Scopes (space separated)" htmlFor="oauth-scopes">
                <Input id="oauth-scopes" mono value={form.scopes} onChange={(e) => setForm({ ...form, scopes: e.target.value })} />
              </Field>
              <Field label="Notes" htmlFor="oauth-notes" className="col-span-full">
                <Textarea id="oauth-notes" className="!min-h-16" value={form.notes} onChange={(e) => setForm({ ...form, notes: e.target.value })} rows={2} />
              </Field>
            </div>
            <div className="flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5">
              <Button type="submit">Save</Button>
              <Button variant="outline" onClick={() => setForm(null)}>
                Cancel
              </Button>
            </div>
          </form>
        )}

        <div className={form ? "border-t-[1.5px] border-ink" : ""}>
          <Grid cols={cols} header={["App", "Issuer", "Client id", "Secret", "Token auth", { label: "Actions", hidden: true }]} minWidth={860} label="OAuth apps" ruled={!form}>
            {apps.map((a) => (
              <Row key={a.id} cols={cols}>
                <Cell clip className="flex items-baseline gap-2">
                  <span className="max-w-full flex-none truncate font-semibold">{a.name}</span>
                  <span className="truncate text-[12px] text-dim">{ago(a.updatedAt)}</span>
                </Cell>
                <Cell mono clip title={a.issuer}>
                  {a.issuer}
                </Cell>
                <Cell mono clip className="text-dim" title={a.clientId}>
                  {a.clientId}
                </Cell>
                <Cell>{a.hasSecret ? <Secret label="Secret stored" /> : <span className="text-dim">—</span>}</Cell>
                <Cell mono clip>
                  {a.tokenAuth}
                </Cell>
                <Cell className="flex justify-end gap-1.5">
                  <Button variant="outline" size="sm" onClick={() => setForm({ id: a.id, name: a.name, issuer: a.issuer, clientId: a.clientId, clientSecret: "", tokenAuth: a.tokenAuth, scopes: a.scopes, notes: a.notes })}>
                    Edit
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    className={DANGER}
                    onClick={async () => {
                      if (!confirm(`Delete the ${a.name} app? Environments connected through it will need to re-authorize.`)) return;
                      const res = await call(`/v1/admin/oauth-apps/${a.id}`, { method: "DELETE" }, "App deleted");
                      if (res) toast("Deleted");
                    }}
                  >
                    Delete
                  </Button>
                </Cell>
              </Row>
            ))}
          </Grid>
        </div>
        {apps.length === 0 && <Blank>No app yet. GitHub and Slack customers use personal tokens until one is configured.</Blank>}
      </Section>
    </div>
  );
}
