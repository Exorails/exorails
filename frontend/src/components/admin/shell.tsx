"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { createContext, useCallback, useContext, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { PANEL_IN, SearchField } from "@/components/app/gateway-bits";
import { Pix } from "@/components/ui/pix";
import { Button } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { api, ApiError } from "@/lib/api";
import { sprite } from "@/lib/pixels";
import { DANGER } from "./bits";

export const adminNav = [
  { href: "/admin", label: "Overview" },
  { href: "/admin/users", label: "Users" },
  { href: "/admin/orgs", label: "Organizations" },
  { href: "/admin/environments", label: "Environments" },
  { href: "/admin/browsers", label: "Browsers" },
  { href: "/admin/catalog", label: "Catalog" },
  { href: "/admin/skills", label: "Skills" },
  { href: "/admin/connectors", label: "Connectors" },
  { href: "/admin/upstreams", label: "Upstreams" },
  { href: "/admin/calls", label: "Calls" },
  { href: "/admin/plans", label: "Plans" },
  { href: "/admin/support", label: "Support" },
  { href: "/admin/content", label: "Content" },
  { href: "/admin/system", label: "System" },
  { href: "/admin/security", label: "Security" },
];

// The staff mark of the console's sidebar, on its 8 × 8 grid.
const STAFF = sprite(["...##...", "...##...", "########", ".######.", "..####..", ".######.", ".##..##.", ".#....#."]);

/**
 * The frame of every admin page: an ink bar that says Staff, so nobody takes
 * the page for a customer screen, over the sections of the back-office. It
 * also holds the dialog the admin asks its questions in.
 */
export function AdminShell({ email, children }: { email: string; children: ReactNode }) {
  return (
    <AdminDialogs>
      <div className="@container mb-5 overflow-hidden rounded-[10px] border-[1.5px] border-ink bg-ground">
        <div className="px-band flex min-h-[30px] items-center gap-2.5 px-3 py-1">
          <Pix sprite={STAFF} className="text-accent" />
          <span className="flex-none font-pixel text-[14px] font-semibold uppercase leading-none tracking-[0.05em] text-ink">Staff</span>
          <span className="flex-none font-pixel text-[12.5px] font-medium uppercase leading-none tracking-[0.05em] text-dim max-[420px]:hidden">Back-office</span>
          <span className="ml-auto min-w-0 truncate font-mono text-[12px] text-dim" title={email}>
            {email}
          </span>
        </div>
        <AdminNav />
      </div>
      {children}
    </AdminDialogs>
  );
}

/** The sections of the back-office: a board of links, or one menu where the board would not fit. */
export function AdminNav() {
  const path = usePathname() ?? "";
  const router = useRouter();
  const on = (href: string) => (href === "/admin" ? path === "/admin" : path === href || path.startsWith(`${href}/`));
  const current = adminNav.find((n) => on(n.href));
  return (
    <>
      <nav aria-label="Staff sections" className="hidden gap-[3px] border-t-[1.5px] border-ink p-[5px] @[460px]:grid @[460px]:grid-cols-4 @[960px]:grid-cols-8">
        {adminNav.map((n) => {
          const active = on(n.href);
          return (
            <Link
              key={n.href}
              href={n.href}
              aria-current={active ? (path === n.href ? "page" : "true") : undefined}
              className={`flex h-[26px] min-w-0 items-center rounded-md border-[1.5px] px-2 text-[13px] no-underline ${active ? "border-ink bg-paper font-semibold text-ink shadow-[2px_2px_0_var(--accent)]" : "border-transparent font-medium text-text hover:bg-paper hover:text-ink"}`}
            >
              <span className="truncate">{n.label}</span>
            </Link>
          );
        })}
      </nav>
      <div className="border-t-[1.5px] border-ink p-2 @[460px]:hidden">
        <select className="px-field font-semibold" aria-label="Staff section" value={current?.href ?? ""} onChange={(e) => e.target.value && router.push(e.target.value)}>
          {!current && <option value="">Choose a section</option>}
          {adminNav.map((n) => (
            <option key={n.href} value={n.href}>
              {n.label}
            </option>
          ))}
        </select>
      </div>
    </>
  );
}

/** A question the admin asks before it acts: a reason, a typed confirmation, a fresh proof of identity. */
export type Question = {
  title: string;
  body?: ReactNode;
  label: string;
  placeholder?: string;
  initial?: string;
  /** The label of the button that answers. */
  confirm: string;
  /** A destructive action: the button takes the bad color. */
  danger?: boolean;
  /** The answer must be exactly this (a typed confirmation). */
  expect?: string;
  /** An empty answer is an answer. */
  optional?: boolean;
  mono?: boolean;
  autoComplete?: string;
};

type AskFn = (q: Question) => Promise<string | null>;

const AskCtx = createContext<AskFn>(async () => null);

const SUDO: Question = {
  title: "Confirm it is you",
  body: "This action asks for a fresh proof: your authenticator code, or your password if two-factor is off.",
  label: "Authenticator code or password",
  confirm: "Confirm",
  mono: true,
  autoComplete: "one-time-code",
};

type Asked = { q: Question; answer: (v: string | null) => void; n: number };

function AdminDialogs({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState<Asked | null>(null);
  const pending = useRef<Asked | null>(null);
  const count = useRef(0);
  const ask = useCallback<AskFn>(
    (q) =>
      new Promise((resolve) => {
        // One question at a time: a second one dismisses the first.
        pending.current?.answer(null);
        count.current += 1;
        const asked = { q, answer: resolve, n: count.current };
        pending.current = asked;
        setOpen(asked);
      }),
    [],
  );
  const done = (asked: Asked, v: string | null) => {
    asked.answer(v);
    if (pending.current !== asked) return;
    pending.current = null;
    setOpen(null);
  };
  return (
    <AskCtx.Provider value={ask}>
      {children}
      {open && <AskDialog key={open.n} q={open.q} onDone={(v) => done(open, v)} />}
    </AskCtx.Provider>
  );
}

/** The question as a modal panel: the field, the answer button, a way out (Cancel, Escape, a click outside). */
function AskDialog({ q, onDone }: { q: Question; onDone: (v: string | null) => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const answered = useRef(false);
  // A click outside closes only when it also started outside: selecting the field's text may end there.
  const pressedOutside = useRef(false);
  const [value, setValue] = useState(q.initial ?? "");
  const id = useId();
  useEffect(() => {
    const d = dialog.current;
    if (!d) return;
    if (!d.open) d.showModal();
    field.current?.focus();
    field.current?.select();
  }, []);
  const finish = (v: string | null) => {
    if (answered.current) return;
    answered.current = true;
    dialog.current?.close();
    onDone(v);
  };
  const ready = q.expect !== undefined ? value.trim() === q.expect : q.optional || value.trim() !== "";
  return (
    <dialog
      ref={dialog}
      aria-labelledby={`${id}-title`}
      aria-describedby={q.body ? `${id}-body` : undefined}
      onClose={() => finish(null)}
      onMouseDown={(e) => {
        pressedOutside.current = e.target === e.currentTarget;
      }}
      onClick={(e) => pressedOutside.current && e.target === e.currentTarget && finish(null)}
      className="fixed inset-0 m-auto h-fit max-h-[calc(100dvh-32px)] w-[min(440px,calc(100vw-32px))] max-w-none overflow-visible border-0 bg-transparent p-0 text-ink backdrop:bg-ink/35"
    >
      <form
        className="px-panel-sm px-lift-blue px-lift-sm"
        style={PANEL_IN}
        onSubmit={(e) => {
          e.preventDefault();
          if (ready) finish(value);
        }}
      >
        <div className="px-panel-head">
          <Pix name={q.danger ? "warn" : "lock"} scale={q.danger ? 2 : 1} className={q.danger ? "text-bad" : "text-accent"} />
          <h2 id={`${id}-title`} className="px-panel-title">
            {q.title}
          </h2>
        </div>
        <div className="grid gap-3 px-3.5 py-3.5">
          {q.body && (
            <p id={`${id}-body`} className="m-0 text-[13.5px] leading-[1.5] text-text">
              {q.body}
            </p>
          )}
          <div>
            <label htmlFor={`${id}-field`} className="mb-1.5 block text-[13px] font-semibold text-ink">
              {q.label}
            </label>
            <input
              ref={field}
              id={`${id}-field`}
              className={`px-field ${q.mono ? "font-mono text-[13px]" : ""}`}
              value={value}
              onChange={(e) => setValue(e.target.value)}
              placeholder={q.placeholder}
              autoComplete={q.autoComplete ?? "off"}
              autoCapitalize="off"
              autoCorrect="off"
              spellCheck={false}
            />
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2.5 border-t-[1.5px] border-ink bg-ground px-3.5 py-2.5">
          <Button type="submit" variant={q.danger ? "outline" : "ink"} className={q.danger ? DANGER : ""} disabled={!ready}>
            {q.confirm}
          </Button>
          <Button variant="outline" onClick={() => finish(null)}>
            Cancel
          </Button>
        </div>
      </form>
    </dialog>
  );
}

/**
 * Admin mutations: on a 403 sudo_required the staff member is asked for a
 * password or authenticator code, then the call is retried. `ask` opens the
 * same dialog for a reason or a typed confirmation.
 */
export function useAdmin() {
  const router = useRouter();
  const toast = useToast();
  const ask = useContext(AskCtx);
  const call = useCallback(
    async <T,>(path: string, init: { method?: string; body?: unknown } = {}, success?: string): Promise<T | null> => {
      const attempt = async () => api<T>(path, init);
      try {
        const res = await attempt();
        if (success) toast(success, "ok");
        router.refresh();
        return res;
      } catch (err) {
        const ae = err as ApiError;
        if (ae.code === "sudo_required") {
          const v = await ask(SUDO);
          if (!v) return null;
          try {
            const code = v.trim();
            await api("/v1/auth/sudo", { method: "POST", body: /^\d{6}$/.test(code) ? { code } : { password: v } });
            const res = await attempt();
            if (success) toast(success, "ok");
            router.refresh();
            return res;
          } catch (err2) {
            toast((err2 as ApiError).message, "bad");
            return null;
          }
        }
        toast(ae.message, "bad");
        return null;
      }
    },
    [router, toast, ask],
  );
  return { call, toast, ask, refresh: () => router.refresh() };
}

/** The search of a list: Enter puts the query in the address, which the page reads. */
export function Search({ placeholder, param = "q", value, className = "" }: { placeholder: string; param?: string; value?: string; className?: string }) {
  const router = useRouter();
  const path = usePathname();
  return (
    <form
      role="search"
      className={`min-w-0 flex-1 basis-[260px] ${className}`}
      onSubmit={(e) => {
        e.preventDefault();
        const v = (new FormData(e.currentTarget).get(param) as string) ?? "";
        router.push(v ? `${path}?${param}=${encodeURIComponent(v)}` : path);
      }}
    >
      {/* Keyed by the query applied, so the field shows it after a filter link dropped it. */}
      <SearchField key={value ?? ""} name={param} defaultValue={value} placeholder={placeholder} aria-label={placeholder} className="max-w-[440px]" />
    </form>
  );
}

// `short` lives in lib/format.ts: this module is a Client Component boundary
// and a function exported from it cannot be called by Server Components.
export { short } from "@/lib/format";
