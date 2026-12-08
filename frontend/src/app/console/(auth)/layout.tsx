import { getLocale, getTranslations } from "next-intl/server";
import Link from "next/link";
import { Lockup } from "@/components/brand/mark";
import { PixelScene } from "@/components/brand/scene";
import { webLink } from "@/lib/locale";

/**
 * The sign-in screens: the headline and the form's panel in one calm column
 * on the ground color, the vault scene beside it on a wide screen.
 */
export default async function AuthLayout({ children }: { children: React.ReactNode }) {
  const t = await getTranslations("auth.layout");
  const locale = await getLocale();
  const legal = "text-dim no-underline hover:text-ink";
  return (
    <div className="flex min-h-screen flex-col bg-ground">
      <header className="flex flex-none items-center px-8 pt-5 max-sm:px-5">
        <a href={webLink("/", locale)} className="flex items-center no-underline">
          <Lockup />
        </a>
      </header>
      <main className="flex flex-1 items-center justify-center px-8 py-9 max-sm:px-4 max-sm:py-7">
        <div className="flex w-full max-w-[1040px] items-center justify-center gap-x-[72px]">
          {/* The scene's natural width is 248 px: twice that, or once on a short window. */}
          <div className="w-[496px] flex-none max-[1099px]:hidden [@media(max-height:699px)]:w-[248px]" style={{ animation: "px-in 0.7s steps(5) both" }}>
            <PixelScene name="vault" className="w-full" />
          </div>
          <div className="w-full max-w-[420px]">{children}</div>
        </div>
      </main>
      <footer className="flex flex-none flex-wrap items-center justify-center gap-x-5 gap-y-1 px-5 pb-6 text-[12.5px] leading-[1.5] text-dim">
        <span>© 2026 Exorails</span>
        <a href={webLink("/terms", locale)} className={legal}>
          {t("terms")}
        </a>
        <a href={webLink("/privacy", locale)} className={legal}>
          {t("privacy")}
        </a>
        <a href={webLink("/security", locale)} className={legal}>
          {t("security")}
        </a>
      </footer>
      <noscript>
        <Link href="/login">{t("signIn")}</Link>
      </noscript>
    </div>
  );
}
