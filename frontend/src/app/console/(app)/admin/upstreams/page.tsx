import { Blank, Cell, Grid, PageHead, Row, Section } from "@/components/admin/bits";
import { Blocklist } from "@/components/admin/blocklist";
import { OAuthAppsAdmin } from "@/components/admin/oauth-apps-admin";
import { ago } from "@/components/ui/primitives";
import { adminGet } from "@/lib/admin-api";
import type { OAuthApp } from "@/lib/types";

type Host = { host: string; servers: number; ok: number; unreachable: number; needsAuth: number; lastProbe: string | null };

export default async function AdminUpstreams() {
  const [hosts, block, apps] = await Promise.all([
    adminGet<{ hosts: Host[] }>("/v1/admin/upstreams"),
    adminGet<{ hosts: string[] }>("/v1/admin/upstreams/blocklist"),
    adminGet<{ apps: OAuthApp[]; redirectUri: string; clientMetadataUrl: string }>("/v1/admin/oauth-apps"),
  ]);
  const list = hosts?.hosts ?? [];
  const cols = "minmax(0,2.2fr) minmax(0,.6fr) minmax(0,.5fr) minmax(0,.8fr) minmax(0,.8fr) minmax(0,.9fr)";
  return (
    <>
      <PageHead title="Upstreams" tag="Platform" />
      <Section title="Hosts" count={list.length}>
        <Grid cols={cols} header={["Host", { label: "Servers", num: true }, { label: "OK", num: true }, { label: "Unreachable", num: true }, { label: "Needs auth", num: true }, "Last probe"]} minWidth={760} label="Upstream hosts">
          {list.map((h) => (
            <Row key={h.host} cols={cols}>
              <Cell mono clip title={h.host}>
                {h.host}
              </Cell>
              <Cell num>{h.servers}</Cell>
              <Cell num>{h.ok}</Cell>
              <Cell num className={h.unreachable ? "font-semibold text-bad" : ""}>
                {h.unreachable}
              </Cell>
              <Cell num className={h.needsAuth ? "font-semibold text-warn" : ""}>
                {h.needsAuth}
              </Cell>
              <Cell clip className="text-dim">
                {ago(h.lastProbe)}
              </Cell>
            </Row>
          ))}
        </Grid>
        {list.length === 0 && <Blank>{hosts ? "No upstream host yet." : "The upstream hosts could not be loaded."}</Blank>}
      </Section>
      <h2 className="px-panel-title mt-6">OAuth apps</h2>
      <p className="m-0 mb-3 mt-1 max-w-[92ch] text-[13.5px] leading-[1.5] text-text">Pre-registered client credentials for providers without dynamic client registration. Matched on the authorization server when a customer connects a server.</p>
      <OAuthAppsAdmin apps={apps?.apps ?? []} redirectUri={apps?.redirectUri ?? ""} clientMetadataUrl={apps?.clientMetadataUrl ?? ""} />
      <Section title="Blocked hosts" className="mt-6">
        <div className="grid gap-3 px-3.5 py-3.5">
          <p className="m-0 max-w-[72ch] text-[13.5px] leading-[1.5] text-text">Hosts the gateway refuses to dial (abuse, legal). One per line. Private and metadata addresses are always refused.</p>
          <Blocklist hosts={block?.hosts ?? []} />
        </div>
      </Section>
    </>
  );
}
