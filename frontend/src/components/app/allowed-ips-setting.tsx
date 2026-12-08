"use client";

import { useTranslations } from "next-intl";
import { Field, Lamp } from "@/components/ui/primitives";

/** True for an IPv4/IPv6 address or CIDR prefix (the API canonicalizes on save). */
export function isAddressOrCidr(line: string): boolean {
  const s = line.trim();
  const [addr, bits, extra] = s.split("/");
  if (extra !== undefined || !addr) return false;
  const v4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/.test(addr);
  const v6 = !v4 && /^[0-9a-f:.]+$/i.test(addr) && addr.includes(":") && (addr.match(/::/g) ?? []).length <= 1 && addr.split(":").length <= 8 && addr.split(":").every((p) => p.length <= 4 || p.includes("."));
  if (!v4 && !v6) return false;
  if (bits === undefined) return true;
  if (!/^\d{1,3}$/.test(bits)) return false;
  const n = Number(bits);
  return v4 ? n <= 32 : n <= 128;
}

/**
 * Environment setting: client addresses allowed to call the environment URL.
 * One IP or CIDR per line; the parent trims and drops blank lines on save.
 */
export function AllowedIPsSetting({ value, onChange, error }: { value: string[]; onChange: (v: string[]) => void; error?: string | null }) {
  const t = useTranslations("allowedIps");
  const lines = value;
  const filled = lines.map((l) => l.trim()).filter(Boolean);
  const bad = filled.filter((l) => !isAddressOrCidr(l));
  const status = filled.length === 0 ? t("empty") : bad.length > 0 ? t("bad", { n: bad.length, lines: bad.slice(0, 3).join(", ") }) : t("ranges", { n: filled.length });
  return (
    <Field label={t("label")} hint={t("hint")} error={error} className="col-span-full" htmlFor="gateway-allowed-ips">
      <textarea
        id="gateway-allowed-ips"
        className="px-field font-mono text-[13px]"
        aria-invalid={bad.length > 0 || undefined}
        rows={Math.min(8, Math.max(3, lines.length + 1))}
        value={lines.join("\n")}
        onChange={(e) => onChange(e.target.value.split(/\r?\n/))}
        placeholder={"203.0.113.0/24\n2001:db8::/32"}
        spellCheck={false}
      />
      <div className={`mt-1.5 flex items-baseline gap-1.5 text-[12.5px] leading-[1.45] ${bad.length > 0 ? "font-medium text-bad" : "text-text"}`}>
        {bad.length > 0 && <Lamp tone="bad" />}
        <span className="min-w-0">{status}</span>
      </div>
    </Field>
  );
}
