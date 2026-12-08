/** Shapes returned by the API, as consumed by the dashboard. */

export type DLPConfig = {
  secrets: boolean;
  creditCards: boolean;
  ibans: boolean;
  emails: boolean;
  customPatterns?: string[];
  mode?: "redact" | "block";
};

export type Environment = {
  id: string;
  orgId: string;
  name: string;
  slug: string;
  /** What the gateway URL carries: opaque and globally unique, unlike the slug. */
  publicId: string;
  toolPrefixMode: string;
  callTimeoutMs: number;
  logArguments: boolean;
  /** How agents may present the token: url (anywhere), header (Authorization header or OAuth), oauth (sign-in only). */
  authPolicy: "url" | "header" | "oauth";
  /** Client addresses allowed to use the URL (CIDRs); empty = any. */
  allowedCidrs: string[];
  /** Lifetime of environment URLs in days; 0 = never expire. */
  keyTtlDays: number;
  /** Serve the shipped guide of every connector present. */
  connectorGuides?: boolean;
  /** Everyone in the company may use the gateway, not only the people listed. */
  openToAll: boolean;
  /** Output DLP redaction / blocking settings. */
  dlpEnabled?: boolean;
  dlpConfig?: DLPConfig;
  configVersion: number;
  suspendedAt: string | null;
  suspendedReason?: string | null;
  createdAt: string;
  updatedAt: string;
};

export type Tool = {
  id: string;
  envId: string;
  catalogId: string | null;
  alias: string;
  label: string;
  url: string;
  transport: string;
  authMode: string;
  headerName: string;
  secretId: string | null;
  headers: { name: string; value: string }[];
  status: string;
  statusReason: string;
  lastProbeAt: string | null;
  toolCount: number;
  toolNames: string[];
  toolFilter: { mode?: string; names?: string[] };
  timeoutMs: number | null;
  createdAt: string;
  kind?: string; // remote | connector
  connector?: string | null;
  connectorConfig?: Record<string, unknown>;
  /** Exorails Connect: the tool reaches its target through a customer machine. */
  machineId?: string | null;
  routeId?: string | null;
  via?: { machineName: string; routeName: string; target: string } | null;
  /** Whose account an OAuth tool uses: one shared, or each calling person's own. */
  grantMode?: GrantMode;
  /** A personal tool: how many people connected their account, and the viewer's own. */
  people?: number;
  mine?: Account;
  /** Upstream tool names (or "*") requiring human approval before execution. */
  approvalTools?: string[];
  approvalTimeoutSeconds?: number;
};

export type ToolApproval = {
  id: string;
  orgId: string;
  envId: string;
  envName?: string;
  envSlug?: string;
  toolServerId: string;
  toolName: string;
  exposedName: string;
  serverAlias: string;
  argumentsRedacted: Record<string, unknown>;
  requestedBy: string | null;
  requestedByLabel: string;
  agent: string;
  status: "pending" | "approved" | "denied" | "expired" | "canceled" | string;
  decidedBy: string | null;
  decidedByEmail?: string | null;
  decisionNote: string;
  expiresAt: string;
  decidedAt: string | null;
  createdAt: string;
};

export type OrgWebhook = {
  id: string;
  orgId: string;
  name: string;
  kind: "generic" | "slack" | "discord" | string;
  url: string;
  hasSecret: boolean;
  events: string[];
  enabled: boolean;
  lastStatus: number | null;
  lastError: string;
  lastSentAt: string | null;
  createdAt: string;
  updatedAt: string;
};

export type GrantMode = "shared" | "personal";

/** A tool a person uses with their own account, and where they stand with it. */
export type Account = {
  toolId: string;
  alias: string;
  label: string;
  connector: string | null;
  catalogId: string | null;
  /** scopes: connected, but the source now needs permissions the connection did not give. */
  status: "connected" | "missing" | "expired" | "scopes";
  account: string | null;
  /** Each account the person connected to the source (several: two Gmail addresses). */
  accounts?: { grantId: string; account: string; status: "connected" | "missing" | "expired" | "scopes" }[];
};

/** A customer machine running the Exorails Connect agent (outbound tunnel). */
export type MachineRoute = { id: string; name: string; host: string; port: number };
export type MachineMetrics = {
  cpuPct: number;
  cpuCores: number;
  load1: number;
  memPct: number;
  memUsedMb: number;
  memTotalMb: number;
  diskPct: number;
  diskUsedGb: number;
  diskTotalGb: number;
  sampledAt: string;
};

export type Machine = {
  id: string;
  name: string;
  os: string;
  arch: string;
  version: string;
  status: "pending" | "active" | "disabled" | string;
  online: boolean;
  lastSeenAt: string | null;
  routes: MachineRoute[];
  /** Latest CPU, RAM and root disk readings reported by the Connect agent. */
  metrics?: MachineMetrics | null;
  /** What the agent reported of its machine when it last connected. */
  hostname?: string;
  addresses?: string[];
  /** For an environment attachment: the routes this environment may use (null = all). */
  routeIds?: string[] | null;
  /** Org-level listing: the environments the machine is attached to. */
  envs?: { id: string; slug: string; name: string }[];
  /** Admin listing. */
  orgId?: string;
  orgName?: string;
};
export type MachineEvent = { ts: string; kind: string; meta?: Record<string, unknown> | null };

export type Secret = { id: string; name: string; createdAt: string; rotatedAt: string | null; lastUsedAt: string | null; usedBy: string[] };

export type Call = {
  id: number;
  ts: string;
  toolName: string;
  agent: string;
  status: string;
  latencyMs: number;
  upstreamMs: number;
  errorCode: string | null;
  errorText: string | null;
  keyId: string | null;
  envId: string;
  orgId: string;
  toolServerId: string | null;
};

export type CatalogEntry = {
  id: string;
  name: string;
  description: string;
  url: string;
  transport: string;
  authMode: string; // none | token | header | oauth | url
  secretName: string | null;
  secretHint: string | null;
  icon: string | null;
  mono: string;
  docsUrl: string | null;
  verified: boolean;
  active: boolean;
  sort: number;
  /** manual (curated) or registry (imported from the MCP Registry). */
  source?: string;
  registryName?: string | null;
  registryStatus?: string | null;
  websiteUrl?: string | null;
  repositoryUrl?: string | null;
  headerName?: string | null;
  hasLogo?: boolean;
  probeStatus?: string | null; // ok | auth | unreachable | error
  probeReason?: string | null;
  probeTools?: number | null;
  probedAt?: string | null;
  /** GitHub star count of the server's repository (null = unknown). */
  stars?: number | null;
  /** OAuth entries: the provider registers clients itself or an app is configured. */
  oauthReady?: boolean;
  /** The authorization server, when known; on a self-hosted entry it means the server authorizes with your own OAuth app. */
  oauthIssuer?: string | null;
  authLocked?: boolean;
  /** remote (an MCP server) or connector (run by the Exorails gateway). */
  kind?: string;
  connector?: string | null;
  connectorSpec?: ConnectorSpec | null;
};

export type ConnectorField = {
  key: string;
  label: string;
  type: string; // text | number | boolean | select | textarea
  placeholder?: string;
  hint?: string;
  default?: unknown;
  options?: string[];
  required?: boolean;
};

export type ConnectorSpec = {
  type: string;
  name: string;
  description: string;
  secretLabel: string;
  secretHint: string;
  /** oauth: the credential is a grant on a SaaS account (Gmail, Outlook…), obtained with an authorize button. */
  secretKind: string; // dsn | url | credentials | oauth
  secretOptional?: boolean;
  /** When set, the credential is several values sent as a JSON object. */
  secretParts?: ConnectorField[] | null;
  fields: ConnectorField[];
  docs: string;
  /** Read with each person's own account by default (a mailbox, a calendar). */
  personal?: boolean;
};

export type OAuthApp = {
  id: string;
  issuer: string;
  name: string;
  clientId: string;
  hasSecret: boolean;
  tokenAuth: string; // post | basic | none
  scopes: string;
  notes: string;
  createdBy: string | null;
  createdAt: string;
  updatedAt: string;
};

export type EnvView = {
  environment: Environment;
  /** Absent for someone who may not use the gateway: no key is minted for them. */
  tokenPrefix?: string;
  urlMasked?: string;
  /** When the viewer's current URL stops working; null = never. */
  keyExpiresAt: string | null;
  url?: string;
  token?: string;
  tools: Tool[];
  secrets: Secret[];
  calls30d: { total: number; errors: number; p95: number } | null;
  /** People listed on the gateway (the whole company when it is open to all): the Access list's count. */
  membersCount?: number;
  /** Everyone who may use the gateway, as the access rule counts them: owners and admins included, people who left the company not. */
  peopleCount?: number;
};

export type EnvMemberRow = { envId: string; userId: string; role: string; createdAt: string; email: string; name: string; orgRole: string };

export type Limits = {
  planCode: string;
  planName: string;
  includedCalls: number;
  blockSize: number;
  blockCents: number;
  baseCents: number;
  interval: string;
  seats: number;
  maxSeats: number;
  extraSeats: number;
  extraSeatCents: number;
  maxEnvs: number;
  maxToolsPerEnv: number;
  callCap: number;
  spendCapCents: number | null;
  retentionHours: number;
  auditDays: number;
  features: Record<string, boolean>;
};

export function statusLabel(s: string): string {
  return s === "ok" ? "ok" : s === "needs_auth" ? "needs authorization" : s === "unreachable" ? "unreachable" : "not probed";
}

export function callStatusCode(s: string): string {
  switch (s) {
    case "ok":
      return "200";
    case "error":
      return "400";
    case "auth":
      return "401";
    case "forbidden":
      return "403";
    case "quota":
      return "429";
    case "timeout":
      return "504";
    case "upstream_error":
      return "502";
  }
  return s;
}

/** A procedure an agent loads on demand, served as a tool named skill__<slug>. */
export type Skill = {
  id: string;
  orgId?: string | null;
  source: "exorails" | "github" | "custom";
  slug: string;
  name: string;
  description: string;
  /** Absent in catalogue listings; present on a detail read and on attached skills. */
  body?: string;
  repositoryUrl?: string | null;
  path?: string | null;
  commitSha?: string | null;
  upstreamSha?: string | null;
  stars?: number | null;
  verified: boolean;
  active: boolean;
  sort: number;
  /** The publisher's avatar or the connector's logo, as an API path; else the monogram. */
  hasLogo?: boolean;
  logoUrl?: string | null;
  mono?: string;
  createdAt: string;
  updatedAt: string;
};
export type EnvSkill = Skill & { enabled: boolean; addedAt: string };
