import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { MachinesPanel } from "@/components/app/machines-panel";
import { Headline, PixTag } from "@/components/ui/primitives";
import { serverApi } from "@/lib/server-api";
import type { Machine } from "@/lib/types";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("machines");
  return { title: t("title") };
}

export default async function MachinesPage() {
  const t = await getTranslations("machines");
  const data = await serverApi<{ machines: Machine[] }>("/v1/machines").catch(() => ({ machines: [] as Machine[] }));
  return (
    <>
      <PixTag>{t("subtitle")}</PixTag>
      <Headline size="28px" className="mt-0.5 font-bold leading-[1.1] tracking-[-0.03em]">
        {t("title")}
      </Headline>
      <MachinesPanel machines={data.machines} />
    </>
  );
}
