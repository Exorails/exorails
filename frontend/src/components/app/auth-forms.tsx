"use client";

import { useLocale, useTranslations } from "next-intl";
import Image from "next/image";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { useEffect, useState, type ReactNode } from "react";
import { api, ApiError } from "@/lib/api";
import { API_URL } from "@/lib/config";
import { webLink } from "@/lib/locale";
import type { PixName } from "@/lib/pixels";
import { Pix } from "@/components/ui/pix";
import { Button, Field, Input, Lamp, LinkButton, PanelHead, Rail } from "@/components/ui/primitives";
import { ErrorLine } from "./gateway-bits";

// The sign-in screens read a size above the console: 40 px fields and buttons.
const FIELD = "min-h-10 text-[15px]";
const SUBMIT = "min-h-10 w-full text-[14.5px]";
const TITLE = "headline m-0 text-[24px] font-bold leading-[1.15] tracking-[-0.03em]";
const TEXT = "m-0 text-[15px] leading-[1.55] text-text";
const LABEL = "text-[13px] font-semibold text-ink";

/** The inside of a sign-in panel: its head in the pixel voice, with a pixel icon, then the form. */
export function AuthBody({ title, icon = "key", children }: { title: string; icon?: PixName; children: ReactNode }) {
  return (
    <>
      <PanelHead title={title} action={<Pix name={icon} scale={icon === "lock" || icon === "shield" ? 1 : 2} className="text-accent" />} />
      <div className="px-5 pb-6 pt-5 max-sm:px-4 max-sm:pb-5">{children}</div>
    </>
  );
}

/** The line that ends a sign-in panel: the way to the other screen. */
function Foot({ children }: { children: ReactNode }) {
  return <p className="px-rule m-0 mt-6 pt-4 text-[14px] leading-[1.5] text-text">{children}</p>;
}

type Config = { github: boolean; google: boolean; x: boolean; microsoft: boolean; oidc?: boolean; oidcName?: string };

function useConfig(): Config {
  const [cfg, setCfg] = useState<Config>({ github: false, google: false, x: false, microsoft: false, oidc: false });
  useEffect(() => {
    api<Config>("/v1/config").then(setCfg).catch(() => {});
  }, []);
  return cfg;
}

// Google's mark in its own colors, for its sign-in button only.
const GOOGLE: [string, string][] = [
  ["#4285f4", "M23 12.245c0-.905-.075-1.565-.236-2.25h-10.54v4.083h6.186c-.124 1.014-.797 2.542-2.294 3.569l-.021.136 3.332 2.53.23.022C21.779 18.417 23 15.593 23 12.245z"],
  ["#34a853", "M12.225 23c3.03 0 5.574-.978 7.433-2.665l-3.542-2.688c-.948.648-2.22 1.1-3.891 1.1a6.745 6.745 0 01-6.386-4.572l-.132.011-3.465 2.628-.045.124C4.043 20.531 7.835 23 12.225 23z"],
  ["#fbbc05", "M5.84 14.175A6.65 6.65 0 015.463 12c0-.758.138-1.491.361-2.175l-.006-.147-3.508-2.67-.115.054A10.831 10.831 0 001 12c0 1.772.436 3.447 1.197 4.938l3.642-2.763z"],
  ["#eb4335", "M12.225 5.253c2.108 0 3.529.892 4.34 1.638l3.167-3.031C17.787 2.088 15.255 1 12.225 1 7.834 1 4.043 3.469 2.197 7.062l3.63 2.763a6.77 6.77 0 016.398-4.572z"],
];

/** The logo on a provider's button, when we ship it; the others are written in plain text. */
function ProviderLogo({ slug }: { slug: string }) {
  if (slug === "google") {
    return (
      <svg width={16} height={16} viewBox="0 0 24 24" aria-hidden="true" className="block flex-none">
        {GOOGLE.map(([fill, d]) => (
          <path key={fill} d={d} fill={fill} />
        ))}
      </svg>
    );
  }
  if (slug === "github" || slug === "x") return <Image unoptimized src={`/brands/${slug}.svg`} alt="" width={16} height={16} className="block flex-none" />;
  return null;
}

function SocialButtons({ next, first = false }: { next: string; first?: boolean }) {
  const t = useTranslations("auth.social");
  const cfg = useConfig();
  const providers: [boolean, string, string][] = [
    [Boolean(cfg.oidc), "oidc", cfg.oidcName || "SSO"],
    [cfg.google, "google", "Google"],
    [cfg.microsoft, "microsoft", "Microsoft"],
    [cfg.github, "github", "GitHub"],
    [cfg.x, "x", "X"],
  ];
  const shown = providers.filter(([on]) => on);
  if (shown.length === 0) return null;
  // On the sign-up page the providers come first, the form after "or".
  const divider = (
    <div className={`flex items-center gap-3 font-pixel text-[12.5px] font-medium uppercase leading-none tracking-[0.05em] text-dim ${first ? "mb-5 mt-5" : "mb-5 mt-6"}`}>
      <span className="px-rule flex-1" />
      {t("or")}
      <span className="px-rule flex-1" />
    </div>
  );
  return (
    <>
      {!first && divider}
      <div className="grid gap-2.5">
        {shown.map(([, slug, label]) => (
          <LinkButton key={slug} href={`${API_URL}/v1/auth/${slug}?next=${encodeURIComponent(next)}`} external variant="outline" className={SUBMIT}>
            <ProviderLogo slug={slug} />
            {t("continue", { provider: label })}
          </LinkButton>
        ))}
      </div>
      {first && divider}
    </>
  );
}

function safeNext(n: string | null): string {
  if (!n || !n.startsWith("/") || n.startsWith("//")) return "/";
  return n;
}

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
type LoginResult = { user: { totpEnabled: boolean }; session: { needsTotp: boolean } };

export function LoginForm() {
  const t = useTranslations("auth.login");
  const router = useRouter();
  const params = useSearchParams();
  const next = safeNext(params.get("next"));
  const [magic, setMagic] = useState(false);
  const [sent, setSent] = useState(false);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<{ msg: string; field?: string } | null>(params.get("error") ? { msg: params.get("error")! } : null);

  if (sent) {
    return (
      <AuthBody title={t("magicEyebrow")}>
        <h2 className={TITLE}>{t("checkInbox")}</h2>
        <p className={`${TEXT} mt-3`}>
          {t("linkSentBefore")} <span className="break-all font-mono text-[13.5px] text-ink">{email}</span> {t("linkSentAfter")}
        </p>
        {/* A packet rides the rail: the link is on its way. */}
        <Rail size="sm" packet className="mt-4" />
        <div className="mt-4">
          <Button variant="link" onClick={() => setSent(false)}>
            {t("differentEmail")}
          </Button>
        </div>
      </AuthBody>
    );
  }
  return (
    <AuthBody title={t("eyebrow")}>
      <form
        className="grid gap-4"
        onSubmit={async (e) => {
          e.preventDefault();
          setError(null);
          if (!EMAIL.test(email.trim())) return setError({ msg: t("validEmail"), field: "email" });
          if (!magic && !password) return setError({ msg: t("enterPassword"), field: "password" });
          setBusy(true);
          try {
            if (magic) {
              await api("/v1/auth/magic", { method: "POST", body: { email } });
              setSent(true);
            } else {
              const res = await api<LoginResult>("/v1/auth/login", { method: "POST", body: { email, password } });
              router.push(res.session.needsTotp ? `/login/totp?next=${encodeURIComponent(next)}` : next);
              router.refresh();
            }
          } catch (err) {
            const ae = err as ApiError;
            setError({ msg: ae.message, field: ae.field });
          } finally {
            setBusy(false);
          }
        }}
      >
        <Field label={t("email")} htmlFor="login-email" error={error?.field === "email" ? error.msg : null}>
          <Input id="login-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@acme.com" autoComplete="email" aria-invalid={error?.field === "email" ? true : undefined} className={FIELD} />
        </Field>
        {!magic && (
          <div>
            <div className="mb-1.5 flex items-baseline justify-between gap-3">
              <label htmlFor="login-password" className={LABEL}>
                {t("password")}
              </label>
              <Link href="/reset" className="px-link text-[12.5px]">
                {t("forgot")}
              </Link>
            </div>
            <Input id="login-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={t("passwordPlaceholder")} autoComplete="current-password" aria-invalid={error?.field === "password" ? true : undefined} className={FIELD} />
            {error?.field === "password" && <ErrorLine className="mt-1.5">{error.msg}</ErrorLine>}
          </div>
        )}
        {error && !error.field && <ErrorLine>{error.msg}</ErrorLine>}
        <Button type="submit" disabled={busy} arrow={!busy} className={SUBMIT}>
          {busy ? "…" : magic ? t("sendLink") : t("logIn")}
        </Button>
      </form>
      <div className="mt-3.5">
        <Button variant="link" onClick={() => setMagic(!magic)}>
          {magic ? t("usePassword") : t("emailLink")}
        </Button>
      </div>
      <SocialButtons next={next} />
      <Foot>
        {t("noAccount")}{" "}
        <Link href={`/register${params.get("plan") ? `?plan=${params.get("plan")}` : ""}`} className="px-link">
          {t("createOne")}
        </Link>
      </Foot>
    </AuthBody>
  );
}

export function RegisterForm() {
  const t = useTranslations("auth.register");
  const locale = useLocale();
  const router = useRouter();
  const params = useSearchParams();
  const plan = params.get("plan");
  const currency = params.get("currency");
  // A plan picked on the pricing page opens its checkout, in the currency
  // picked there; a page asked for (renting a computer agent) opens next.
  const asked = params.get("next");
  const next = plan ? `/billing?plan=${encodeURIComponent(plan)}${currency ? `&currency=${encodeURIComponent(currency)}` : ""}` : asked ? safeNext(asked) : "/gateways?new=1";
  const [name, setName] = useState("");
  const [company, setCompany] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<{ msg: string; field?: string } | null>(null);
  const bad = (field: string) => (error?.field === field ? true : undefined);
  return (
    <AuthBody title={t("eyebrow")} icon="user">
      <SocialButtons next={next} first />
      <form
        className="grid gap-4"
        onSubmit={async (e) => {
          e.preventDefault();
          setError(null);
          if (!name.trim()) return setError({ msg: t("enterName"), field: "name" });
          if (!EMAIL.test(email.trim())) return setError({ msg: t("validEmail"), field: "email" });
          if (password.length < 8) return setError({ msg: t("passwordLength"), field: "password" });
          setBusy(true);
          try {
            await api("/v1/auth/register", { method: "POST", body: { name, email, password, company } });
            router.push(next);
            router.refresh();
          } catch (err) {
            const ae = err as ApiError;
            setError({ msg: ae.message, field: ae.field });
          } finally {
            setBusy(false);
          }
        }}
      >
        <div className="grid gap-x-3 gap-y-4 min-[420px]:grid-cols-2">
          <Field label={t("yourName")} htmlFor="register-name" error={error?.field === "name" ? error.msg : null}>
            <Input id="register-name" value={name} onChange={(e) => setName(e.target.value)} placeholder={t("namePlaceholder")} autoComplete="name" aria-invalid={bad("name")} className={FIELD} />
          </Field>
          <Field label={t("company")} htmlFor="register-company" error={error?.field === "company" ? error.msg : null}>
            <Input id="register-company" value={company} onChange={(e) => setCompany(e.target.value)} placeholder={t("companyPlaceholder")} autoComplete="organization" aria-invalid={bad("company")} className={FIELD} />
          </Field>
        </div>
        <Field label={t("email")} htmlFor="register-email" error={error?.field === "email" ? error.msg : null}>
          <Input id="register-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder={t("emailPlaceholder")} autoComplete="email" aria-invalid={bad("email")} className={FIELD} />
        </Field>
        <Field label={t("password")} htmlFor="register-password" error={error?.field === "password" ? error.msg : null}>
          <Input id="register-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={t("passwordPlaceholder")} autoComplete="new-password" aria-invalid={bad("password")} className={FIELD} />
        </Field>
        {error && !error.field && <ErrorLine>{error.msg}</ErrorLine>}
        <Button type="submit" disabled={busy} arrow={!busy} className={SUBMIT}>
          {busy ? "…" : t("create")}
        </Button>
      </form>
      <p className="m-0 mt-3.5 text-[12.5px] leading-[1.5] text-dim">
        {t.rich("terms", {
          terms: (c) => (
            <a href={webLink("/terms", locale)} className="font-medium text-text underline underline-offset-[3px] hover:text-ink">
              {c}
            </a>
          ),
          privacy: (c) => (
            <a href={webLink("/privacy", locale)} className="font-medium text-text underline underline-offset-[3px] hover:text-ink">
              {c}
            </a>
          ),
        })}
      </p>
      <Foot>
        {t("haveAccount")}{" "}
        <Link href="/login" className="px-link">
          {t("logIn")}
        </Link>
      </Foot>
    </AuthBody>
  );
}

/** Consumes a one-time token (magic link, verification, invite). */
export function TokenConsumer({ endpoint, body, successPath, title, working, failed, icon }: { endpoint: string; body: (token: string) => unknown; successPath: string; title: string; working: string; failed: string; icon?: PixName }) {
  const t = useTranslations("auth.token");
  const router = useRouter();
  const params = useSearchParams();
  const [apiError, setApiError] = useState<string | null>(null);
  const token = params.get("token");
  const error = !token ? t("incomplete") : apiError;
  useEffect(() => {
    if (!token) return;
    api(endpoint, { method: "POST", body: body(token) })
      .then(() => {
        router.push(successPath);
        router.refresh();
      })
      .catch((err: ApiError) => setApiError(err.message));
  }, [token, endpoint, body, successPath, router]);
  return (
    <AuthBody title={title} icon={icon}>
      {error ? (
        <>
          <h2 className={TITLE}>{failed}</h2>
          <ErrorLine className="mt-3">{error}</ErrorLine>
          <Foot>
            <Link href="/login" className="px-link">
              {t("back")}
            </Link>
          </Foot>
        </>
      ) : (
        <div role="status">
          <p className="m-0 flex items-center gap-2.5 text-[15px] font-medium leading-[1.5] text-ink">
            <Lamp tone="busy" live />
            {working}
          </p>
          <Rail size="sm" className="mt-3.5" />
        </div>
      )}
    </AuthBody>
  );
}

export function ResetForm() {
  const t = useTranslations("auth.reset");
  const router = useRouter();
  const params = useSearchParams();
  const token = params.get("token");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [sent, setSent] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  if (token) {
    return (
      <AuthBody title={t("newPassword")} icon="lock">
        <form
          className="grid gap-4"
          onSubmit={async (e) => {
            e.preventDefault();
            setError(null);
            setBusy(true);
            try {
              await api("/v1/auth/password/reset/consume", { method: "POST", body: { token, password } });
              router.push("/");
              router.refresh();
            } catch (err) {
              setError((err as ApiError).message);
            } finally {
              setBusy(false);
            }
          }}
        >
          <Field label={t("password")} htmlFor="reset-password" error={error}>
            <Input id="reset-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={t("passwordPlaceholder")} autoComplete="new-password" aria-invalid={error ? true : undefined} className={FIELD} autoFocus />
          </Field>
          <Button type="submit" disabled={busy} arrow={!busy} className={SUBMIT}>
            {t("saveLogin")}
          </Button>
        </form>
      </AuthBody>
    );
  }
  if (sent) {
    return (
      <AuthBody title={t("resetEyebrow")} icon="lock">
        <h2 className={TITLE}>{t("checkInbox")}</h2>
        <p className={`${TEXT} mt-3`}>{t("resetSent", { email })}</p>
        {/* A packet rides the rail: the link is on its way. */}
        <Rail size="sm" packet className="mt-4" />
      </AuthBody>
    );
  }
  return (
    <AuthBody title={t("resetTitle")} icon="lock">
      <form
        className="grid gap-4"
        onSubmit={async (e) => {
          e.preventDefault();
          setError(null);
          setBusy(true);
          try {
            await api("/v1/auth/password/reset", { method: "POST", body: { email } });
            setSent(true);
          } catch (err) {
            setError((err as ApiError).message);
          } finally {
            setBusy(false);
          }
        }}
      >
        <Field label={t("email")} htmlFor="reset-email" error={error}>
          <Input id="reset-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@acme.com" autoComplete="email" aria-invalid={error ? true : undefined} className={FIELD} />
        </Field>
        <Button type="submit" disabled={busy} arrow={!busy} className={SUBMIT}>
          {t("emailMeLink")}
        </Button>
      </form>
      <Foot>
        <Link href="/login" className="px-link">
          {t("back")}
        </Link>
      </Foot>
    </AuthBody>
  );
}

export function TotpForm() {
  const t = useTranslations("auth.totp");
  const router = useRouter();
  const params = useSearchParams();
  const next = safeNext(params.get("next"));
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  return (
    <AuthBody title={t("eyebrow")} icon="shield">
      <form
        className="grid gap-4"
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true);
          setError(null);
          try {
            await api("/v1/auth/totp/verify", { method: "POST", body: { code } });
            router.push(next);
            router.refresh();
          } catch (err) {
            setError((err as ApiError).message);
          } finally {
            setBusy(false);
          }
        }}
      >
        <Field label={t("code")} htmlFor="totp-code" error={error} hint={t("hint")}>
          {/* The six digits in the pixel voice, spaced like a code. */}
          <Input
            id="totp-code"
            value={code}
            onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
            inputMode="numeric"
            autoComplete="one-time-code"
            placeholder="123456"
            aria-invalid={error ? true : undefined}
            className="min-h-[46px] font-pixel text-[22px] font-semibold tracking-[0.3em] tabular-nums"
            autoFocus
          />
        </Field>
        <Button type="submit" disabled={busy || code.length !== 6} arrow className={SUBMIT}>
          {t("continue")}
        </Button>
      </form>
    </AuthBody>
  );
}
