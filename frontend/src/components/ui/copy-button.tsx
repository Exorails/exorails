"use client";

import { useTranslations } from "next-intl";
import { useState } from "react";
import { Pix } from "./pix";
import { Button } from "./primitives";

/** Copies `text`; the pixel copy icon turns into a check for a moment. */
export function CopyButton({ text, label, copiedLabel, variant = "outline", size = "md", className = "" }: { text: string; label?: string; copiedLabel?: string; variant?: "outline" | "ink"; size?: "sm" | "md" | "lg"; className?: string }) {
  const t = useTranslations("common");
  const [copied, setCopied] = useState(false);
  return (
    <Button
      variant={variant}
      size={size}
      className={className}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
        } catch {
          /* clipboard unavailable */
        }
        setCopied(true);
        setTimeout(() => setCopied(false), 1600);
      }}
    >
      {copied ? <Pix name="check" /> : <Pix name="copy" />}
      <span aria-live="polite">{copied ? (copiedLabel ?? t("copied")) : (label ?? t("copy"))}</span>
    </Button>
  );
}
