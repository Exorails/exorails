import type { Metadata } from "next";
import Link from "next/link";
import { getTranslations } from "next-intl/server";
import type { ReactNode } from "react";
import { Lockup } from "@/components/brand/mark";
import { LinkButton, PixTag, Rail } from "@/components/ui/primitives";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("notFound.meta");
  return { title: t("title"), description: t("description"), alternates: { canonical: null }, openGraph: null, twitter: null };
}

const word = (chunks: ReactNode) => <span className="px-word">{chunks}</span>;

export default async function NotFound() {
  const t = await getTranslations("notFound");
  return (
    <div className="flex min-h-screen flex-col bg-ground">
      <header className="flex flex-none items-center px-8 pt-5 max-sm:px-5">
        <Link href="/" className="flex items-center no-underline">
          <Lockup />
        </Link>
      </header>
      <main className="flex flex-1 items-center justify-center">
        <div className="container-x flex flex-col items-center py-[104px] text-center max-sm:py-[72px]">
          <PixTag>{t("tag")}</PixTag>
          <h1 className="headline m-0 mt-5 text-[length:clamp(36px,5vw,56px)] leading-[0.98] tracking-[-0.045em]">{t.rich("title", { w: word })}</h1>
          <p className="m-0 mt-6 max-w-[32em] text-pretty text-[16px] leading-[1.6] text-text">{t("lead")}</p>
          <Rail speed={6} className="mt-10 w-full max-w-[420px]" />
          <div className="mt-9 flex flex-wrap items-center justify-center gap-x-7 gap-y-4">
            <LinkButton href="/" arrow>
              {t("backToConsole")}
            </LinkButton>
          </div>
        </div>
      </main>
    </div>
  );
}
