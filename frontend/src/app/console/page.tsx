import { redirect } from "next/navigation";
import { getSession } from "@/lib/server-api";

/** Everyone lands on their gateways: admins configure them, members connect their agents. */
export default async function ConsoleRoot() {
  const session = await getSession();
  if (!session) redirect("/login");
  redirect("/gateways");
}
