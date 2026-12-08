"use client";

import { useTranslations } from "next-intl";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { api, ApiError } from "@/lib/api";
import { Button, Field, Input, Panel, PanelHead } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { ErrorLine } from "./gateway-bits";
import { PanelNote, PanelRow } from "./panel-bits";

export type Company = { id: string; name: string; planCode: string };

/** The company's settings: its name, and where its data lives. */
export function CompanyPanel({ company, canEdit }: { company: Company; canEdit: boolean }) {
  const t = useTranslations("company");
  const router = useRouter();
  const toast = useToast();
  const [name, setName] = useState(company.name);
  const [error, setError] = useState<{ field?: string; msg: string } | null>(null);
  const [saving, setSaving] = useState(false);
  const save = async (body: Record<string, unknown>) => {
    setSaving(true);
    setError(null);
    try {
      await api("/v1/org", { method: "PATCH", body });
      toast(t("saved"), "ok");
      router.refresh();
    } catch (err) {
      const ae = err as ApiError;
      setError({ field: ae.field, msg: ae.message });
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="mt-4 grid items-start gap-4 min-[1100px]:grid-cols-2">
      <Panel size="sm">
        <PanelHead title={t("company")} />
        <form
          className="flex flex-wrap items-end gap-2.5 px-3.5 pb-3.5 pt-3"
          onSubmit={(e) => {
            e.preventDefault();
            void save({ name });
          }}
        >
          <Field label={t("name")} htmlFor="company-name" error={error?.field === "name" ? error.msg : null} className="min-w-[200px] flex-1">
            <Input id="company-name" value={name} onChange={(e) => setName(e.target.value)} disabled={!canEdit} />
          </Field>
          {canEdit && (
            <Button type="submit" variant="outline" className="min-h-[34px]" disabled={saving}>
              {t("save")}
            </Button>
          )}
          {error && !error.field && <ErrorLine className="w-full">{error.msg}</ErrorLine>}
        </form>
      </Panel>
      <Panel size="sm">
        <PanelHead title={t("data")} />
        <PanelRow first>
          <div className="min-w-0">
            <div className="text-[14px] font-semibold leading-[1.35] text-ink">{t("region")}</div>
            <div className="text-[12.5px] leading-[1.35] text-dim">{t("regionHint")}</div>
          </div>
          <span className="font-mono text-[13px] text-ink">{t("paris")}</span>
        </PanelRow>
        <PanelNote icon="eye">{t("note")}</PanelNote>
      </Panel>
    </div>
  );
}
