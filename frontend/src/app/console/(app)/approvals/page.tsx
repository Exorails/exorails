import type { Metadata } from "next";
import { getTranslations } from "next-intl/server";
import { redirect } from "next/navigation";
import { ApprovalsPanel } from "@/components/app/approvals-panel";
import { Headline, PixTag } from "@/components/ui/primitives";
import { getSession, serverApi } from "@/lib/server-api";
import type { ToolApproval } from "@/lib/types";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("approvals");
  return { title: t("title") };
}

export default async function ApprovalsPage() {
  const session = await getSession();
  if (!session) redirect("/login");
  const data = await serverApi<{ approvals: ToolApproval[]; pendingCount: number; role: string }>("/v1/approvals?status=pending&limit=80").catch(() => ({
    approvals: [] as ToolApproval[],
    pendingCount: 0,
    role: "member",
  }));
  const t = await getTranslations("approvals");
  return (
    <>
      <PixTag>{t("eyebrow")}</PixTag>
      <Headline size="28px" className="mt-0.5 font-bold leading-[1.1] tracking-[-0.03em]">
        {t("title")}
      </Headline>
      <p className="m-0 mt-2 max-w-[80ch] text-[14px] leading-[1.5] text-text">{t("subtitle")}</p>
      <ApprovalsPanel initial={data} />
    </>
  );
}
