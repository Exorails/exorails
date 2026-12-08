/** Types and formatters for the isolated Chrome browser per gateway. */

export type BrowserMode = "personal" | "shared";
export type BrowserViewerAccess = "admins" | "members";
export type BrowserPolicyMode = "open" | "allowlist" | "blacklist";

export type BrowserEntitlement = {
  workerConfigured: boolean;
  available: boolean;
  includedInPlan: boolean;
  addonAvailable: boolean;
  addonActive: boolean;
  addonStatus: string;
  addonPriceCents: number;
  addonPeriodEnd?: string | null;
  addonCancelAt?: string | null;
  currency: string;
  sharedAllowed: boolean;
  monthlyMinutes: number; // -1 = unlimited
  usedMinutes: number;
  maxConcurrent: number;
};

export type EnvBrowserSettings = {
  envId: string;
  enabled: boolean;
  mode: BrowserMode;
  sharedViewerAccess: BrowserViewerAccess;
  policyMode: BrowserPolicyMode;
  policyDomains: string[];
  updatedAt: string;
};

export type BrowserProfileView = {
  id: string;
  mode: BrowserMode;
  status: "idle" | "running";
  humanActive: boolean;
  agentsPaused: boolean;
  archiveBytes: number;
  lastActiveAt?: string | null;
  activeSeconds: number;
};

export type EnvBrowserStatus = {
  entitlement: BrowserEntitlement;
  settings: EnvBrowserSettings;
  profile?: BrowserProfileView | null;
  canOpen: boolean;
  canManage: boolean;
  canReset: boolean;
};

export type AdminBrowserWorker = {
  id: string;
  name: string;
  region: string;
  controlUrl: string;
  viewerUrl: string;
  maxSessions: number;
  enabled: boolean;
  draining: boolean;
  fromEnv: boolean;
  healthy: boolean;
  activeSessions: number;
  error?: string;
  createdAt: string;
};

export type AdminBrowserSession = {
  profileId: string;
  label: string;
  status: string;
  humanActive: boolean;
  agentsPaused: boolean;
  activeSeconds: number;
  startedAt: string;
  lastActiveAt: string;
  currentUrl?: string;
  title?: string;
  workerId?: string;
  workerName?: string;
};

export type AdminBrowserProfile = {
  id: string;
  orgId: string;
  orgName: string;
  envId: string;
  envName: string;
  envSlug: string;
  userId?: string | null;
  userEmail?: string | null;
  mode: BrowserMode;
  status: string;
  archiveBytes: number;
  lastActiveAt?: string | null;
  createdAt: string;
};

export type AdminBrowsersOverview = {
  workerConfigured: boolean;
  workerHealthy: boolean;
  workerUrl?: string;
  jwtPublicKey?: string;
  workers: AdminBrowserWorker[];
  activeSessions: AdminBrowserSession[];
  profiles: AdminBrowserProfile[];
};

export const BROWSER_MCP_TOOLS = [
  "browser_navigate",
  "browser_snapshot",
  "browser_click",
  "browser_type",
  "browser_select",
  "browser_press",
  "browser_scroll",
  "browser_wait",
  "browser_screenshot",
  "browser_tabs",
  "browser_back",
  "browser_forward",
  "browser_request_human",
] as const;

export function fmtBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function fmtHoursMinutes(minutes: number): string {
  if (minutes < 0) return "∞";
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  if (h === 0) return `${m} min`;
  if (m === 0) return `${h}h`;
  return `${h}h ${m}m`;
}
