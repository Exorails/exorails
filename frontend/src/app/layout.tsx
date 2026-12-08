import type { Metadata } from "next";
import localFont from "next/font/local";
import { NextIntlClientProvider } from "next-intl";
import { getLocale, getTranslations } from "next-intl/server";
import "./globals.css";
import { ToastProvider } from "@/components/ui/toast";

// Bundled local typefaces — zero external font requests.
const display = localFont({ src: "./fonts/bricolage-grotesque.woff2", weight: "600 800", variable: "--font-display", display: "swap" });
const sans = localFont({ src: "./fonts/onest.woff2", weight: "400 600", variable: "--font-sans", display: "swap" });
const pixel = localFont({ src: "./fonts/pixelify-sans.woff2", weight: "500 700", variable: "--font-pixel", display: "swap", adjustFontFallback: false, fallback: ["monospace"] });
const mono = localFont({ src: "./fonts/spline-sans-mono.woff2", weight: "400 500", variable: "--font-mono", display: "swap", adjustFontFallback: false, fallback: ["monospace"] });
const symbols = localFont({
  src: "./fonts/onest-symbols.woff2",
  weight: "400 600",
  variable: "--font-symbols",
  display: "swap",
  preload: false,
  adjustFontFallback: false,
  declarations: [{ prop: "unicode-range", value: "U+2190-2193, U+2196-2199, U+2248, U+2260, U+2264-2265" }],
});

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("meta");
  return {
    title: { default: t("title"), template: "%s · Exorails" },
    description: t("description"),
    applicationName: "Exorails",
    icons: { icon: [{ url: "/icon.svg", type: "image/svg+xml" }, { url: "/icon.png", type: "image/png", sizes: "512x512" }], apple: "/apple-icon.png" },
  };
}

export default async function RootLayout({ children }: { children: React.ReactNode }) {
  const locale = await getLocale();
  return (
    <html lang={locale} data-app="console" className={`${display.variable} ${sans.variable} ${pixel.variable} ${mono.variable} ${symbols.variable}`}>
      <body>
        <NextIntlClientProvider>
          <ToastProvider>{children}</ToastProvider>
        </NextIntlClientProvider>
      </body>
    </html>
  );
}
