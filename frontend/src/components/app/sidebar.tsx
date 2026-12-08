"use client";

import { useLocale, useTranslations } from "next-intl";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { Lockup } from "@/components/brand/mark";
import { Pix } from "@/components/ui/pix";
import { Button, Chip, Meter, Rail, fmtNum } from "@/components/ui/primitives";
import { api, setOrgCookie } from "@/lib/api";
import { SELF_HOSTED } from "@/lib/config";
import { webLink } from "@/lib/locale";
import { sprite, type PixName, type Sprite } from "@/lib/pixels";
import type { Session } from "@/lib/server-api";

type EnvRow = { id: string; name: string; slug: string };
type OrgInfo = { org: { id: string; name: string; planCode: string; kind: string }; role: string } | null;
/** The month's calls against the plan's allowance (GET /v1/billing). */
export type SidebarUsage = { plan: string; calls: number; included: number; capReached: boolean };
type Props = { session: Session; envs: EnvRow[]; org: OrgInfo; usage: SidebarUsage | null; pendingApprovals?: number; showBilling?: boolean; showAgents?: boolean; selfHosted?: boolean };

// The staff link's icon, on the sidebar's 8 × 8 grid.
const STAFF = sprite(["...##...", "...##...", "########", ".######.", "..####..", ".######.", ".##..##.", ".#....#."]);

function initials(s: string): string {
  const words = s.trim().split(/[\s@._-]+/).filter(Boolean);
  return ((words[0]?.[0] ?? "") + (words[1]?.[0] ?? words[0]?.[1] ?? "")).toUpperCase();
}

function NavItem({ href, label, active, current, icon, badge }: { href: string; label: string; active: boolean; current: boolean; icon: PixName | Sprite; badge?: number }) {
  return (
    <Link
      href={href}
      aria-current={current ? "page" : active ? "true" : undefined}
      className={`flex h-[30px] flex-none items-center gap-2.5 rounded-lg border-[1.5px] px-2 text-[14px] no-underline ${active ? "border-ink bg-paper font-semibold text-ink shadow-[3px_3px_0_var(--accent)]" : "border-transparent font-medium text-text hover:bg-paper hover:text-ink"}`}
    >
      {typeof icon === "string" ? <Pix name={icon} className={active ? "text-accent" : ""} /> : <Pix sprite={icon} className={active ? "text-accent" : ""} />}
      <span className="min-w-0 flex-1 truncate">{label}</span>
      {typeof badge === "number" && badge > 0 && (
        <span className="rounded bg-warn px-1.5 py-[1px] font-mono text-[11px] font-bold leading-none text-paper">{badge}</span>
      )}
    </Link>
  );
}

/**
 * The console's navigation: the gateways first, then the company. Members see
 * only what they can use. A column on wide screens; on phones a bar at the top
 * whose Menu button opens the same panel as a drawer.
 */
export function Sidebar(props: Props) {
  const t = useTranslations("sidebar");
  const path = usePathname() ?? "";
  // The drawer remembers the page it was opened on: following a link in it
  // changes the page, which closes it.
  const [openOn, setOpenOn] = useState<string | null>(null);
  const open = openOn === path;
  const setOpen = (v: boolean | ((o: boolean) => boolean)) => setOpenOn((typeof v === "function" ? v(open) : v) ? path : null);
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setOpenOn(null);
    document.addEventListener("keydown", onKey);
    document.body.style.overflow = "hidden";
    return () => {
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = "";
    };
  }, [open]);
  const shell = "box-border flex flex-col overflow-y-auto border-r-[1.5px] border-ink bg-ground px-3 pb-3 pt-4";
  return (
    <>
      <aside className={`sticky top-0 h-screen w-[212px] flex-none max-md:hidden ${shell}`}>
        <Menu {...props} />
      </aside>
      <div className="fixed inset-x-0 top-0 z-40 flex h-14 items-center justify-between gap-3 border-b-[1.5px] border-ink bg-ground px-4 md:hidden">
        <Link href="/gateways" className="flex items-center no-underline">
          <Lockup />
        </Link>
        <Button variant="outline" size="sm" aria-expanded={open} aria-controls="console-menu" onClick={() => setOpen((o) => !o)}>
          {open ? t("closeMenu") : t("menu")}
        </Button>
      </div>
      {open && (
        <div className="fixed inset-0 z-50 md:hidden">
          <button type="button" aria-label={t("closeMenu")} className="absolute inset-0 cursor-default border-0 bg-ink/35" onClick={() => setOpen(false)} />
          <aside id="console-menu" className={`absolute inset-y-0 left-0 w-[84%] max-w-[300px] ${shell}`}>
            <Menu {...props} />
          </aside>
        </div>
      )}
    </>
  );
}

function Menu({ session, envs, org, usage, pendingApprovals = 0, showBilling = true, showAgents = true, selfHosted = false }: Props) {
  const t = useTranslations("sidebar");
  const locale = useLocale();
  const path = usePathname() ?? "";
  const router = useRouter();
  const [switching, setSwitching] = useState(false);
  const isGateways = path.startsWith("/gateways");
  const currentSlug = isGateways ? path.split("/")[2] : undefined;
  const plan = org?.org.planCode ?? "free";
  const admin = !org || org.role !== "member";
  const company = org?.org.name ?? session.orgs[0]?.name ?? "";
  const person = session.user.name || session.user.email;
  const role = org?.role === "owner" || org?.role === "admin" || org?.role === "member" ? org.role : null;
  const stations = envs.length + (admin ? 1 : 0);
  const badge = (
    <span aria-hidden="true" className="grid h-5 w-5 flex-none place-items-center rounded bg-ink font-pixel text-[14px] leading-none text-paper">
      {company.trim().charAt(0).toUpperCase()}
    </span>
  );
  const plate = "mb-3 mt-3.5 flex flex-none items-center gap-2 rounded-lg border-[1.5px] border-ink bg-paper px-2 py-[5px] text-[13.5px] font-semibold text-ink";
  return (
    <>
      <Link href="/gateways" className="flex flex-none items-center px-1.5 no-underline">
        <Lockup />
      </Link>
      {session.orgs.length > 1 ? (
        <label className={`relative focus-within:shadow-[3px_3px_0_var(--accent)] ${plate}`}>
          {badge}
          <select
            className="min-w-0 flex-1 cursor-pointer appearance-none truncate border-0 bg-transparent p-0 pr-4 font-semibold text-ink focus:shadow-none"
            value={org?.org.id ?? ""}
            disabled={switching}
            onChange={(e) => {
              setSwitching(true);
              setOrgCookie(e.target.value);
              router.refresh();
              setTimeout(() => setSwitching(false), 500);
            }}
            aria-label={t("company")}
          >
            {session.orgs.map((o) => (
              <option key={o.id} value={o.id}>
                {o.name}
              </option>
            ))}
          </select>
          <Pix name="down" scale={1} className="pointer-events-none absolute right-2.5" />
        </label>
      ) : company ? (
        <div className={plate}>
          {badge}
          <span className="truncate">{company}</span>
        </div>
      ) : (
        <div className="h-4 flex-none" />
      )}
      <nav aria-label={t("menu")} className="flex flex-none flex-col">
        <NavItem href="/gateways" label={t("gateways")} icon="nGate" active={isGateways} current={path === "/gateways"} />
        {stations > 0 && (
          <div className="relative mb-[7px] ml-[15px] mt-[3px] pl-[18px]">
            {stations > 1 && <Rail vertical size="sm" className="absolute bottom-2.5 left-0 top-2.5 min-h-0" />}
            {envs.map((e) => {
              const on = currentSlug === e.slug;
              return (
                <Link key={e.id} href={`/gateways/${e.slug}`} aria-current={on ? (path === `/gateways/${e.slug}` ? "page" : "true") : undefined} className={`relative flex h-[25px] items-center text-[13.5px] no-underline ${on ? "font-semibold text-ink" : "text-text hover:text-ink"}`}>
                  <span aria-hidden="true" className={`absolute left-[-19px] box-border h-2 w-2 border-[1.5px] ${on ? "border-accent bg-accent" : "border-ink bg-paper"}`} />
                  <span className="truncate">{e.name}</span>
                </Link>
              );
            })}
            {admin && (
              <Link href="/gateways?new=1" className="relative flex h-[25px] items-center text-[13px] text-dim no-underline hover:text-ink">
                <span aria-hidden="true" className="absolute left-[-19px] box-border h-2 w-2 border-[1.5px] border-dashed border-dim bg-ground" />
                <span className="truncate">{t("newGateway")}</span>
              </Link>
            )}
          </div>
        )}
        {showAgents && <NavItem href="/agents" label={t("agents")} icon="nAgent" active={path.startsWith("/agents")} current={path === "/agents"} />}
        <NavItem href="/approvals" label={t("approvals")} icon="shield" active={path.startsWith("/approvals")} current={path === "/approvals"} badge={pendingApprovals} />
        {admin && (
          <>
            <NavItem href="/members" label={t("members")} icon="nPeople" active={path.startsWith("/members")} current={path === "/members"} />
            <NavItem href="/activity" label={t("activity")} icon="nLog" active={path === "/activity"} current={path === "/activity"} />
          </>
        )}
        <NavItem href="/machines" label={t("network")} icon="nNet" active={path.startsWith("/machines")} current={path === "/machines"} />
        {admin && showBilling && <NavItem href="/billing" label={t("billing")} icon="nCard" active={path.startsWith("/billing")} current={path === "/billing"} />}
        <NavItem href="/settings" label={t("settings")} icon="nGear" active={path.startsWith("/settings")} current={path === "/settings"} />
        {session.user.isStaff && (
          <>
            <div className="px-rule mx-2 my-2" />
            <NavItem href="/admin" label={t("staff")} icon={STAFF} active={path.startsWith("/admin")} current={path === "/admin"} />
          </>
        )}
      </nav>
      <div className="min-h-4 flex-1" />
      {usage && (
        <Link href="/billing" className="block flex-none rounded-lg border-[1.5px] border-ink bg-paper px-2.5 pb-2.5 pt-[9px] text-ink no-underline hover:shadow-[3px_3px_0_var(--accent)]">
          <span className="flex items-baseline justify-between gap-2">
            <span className="px-tag min-w-0 truncate">{usage.plan}</span>
            <span className="flex-none text-[12px] text-dim">{t("usageLabel")}</span>
          </span>
          {usage.included > 0 && <Meter pct={(usage.calls / usage.included) * 100} tone={usage.capReached ? "bad" : "accent"} live={!usage.capReached} decorative className="mt-[7px]" />}
          <span className="mt-1.5 block font-mono text-[12px] text-text">{usage.included > 0 ? t("usageOf", { n: fmtNum(usage.calls, locale), max: fmtNum(usage.included, locale) }) : fmtNum(usage.calls, locale)}</span>
        </Link>
      )}
      <div className="mt-2.5 flex flex-none items-center gap-[9px] px-1">
        <span aria-hidden="true" className="grid h-[26px] w-[26px] flex-none place-items-center rounded-md bg-ink font-pixel text-[13px] leading-none text-paper">
          {initials(person)}
        </span>
        <span className="flex min-w-0 flex-col leading-[1.25]">
          <span className="truncate text-[13.5px] font-semibold text-ink" title={person}>
            {person}
          </span>
          {session.user.name && (
            <span className="truncate text-[12px] text-dim" title={session.user.email}>
              {session.user.email}
            </span>
          )}
        </span>
      </div>
      <div className="mt-2 flex flex-none flex-wrap items-center gap-x-2 gap-y-1.5 px-1">
        {role && <Chip>{t(`roles.${role}`)}</Chip>}
        {!usage && <Chip className="font-pixel uppercase tracking-[0.04em]">{plan}</Chip>}
        <button
          type="button"
          className="px-link ml-auto border-0 bg-transparent p-0 text-[12.5px]"
          onClick={async () => {
            await api("/v1/auth/logout", { method: "POST" }).catch(() => {});
            window.location.assign(SELF_HOSTED || selfHosted ? "/login" : webLink("/", locale));
          }}
        >
          {t("logout")}
        </button>
      </div>
    </>
  );
}
