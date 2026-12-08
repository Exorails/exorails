import "server-only";

import { serverApi } from "./server-api";

/** Server-side admin fetch that degrades to null on failure. */
export async function adminGet<T>(path: string): Promise<T | null> {
  try {
    return await serverApi<T>(path);
  } catch {
    return null;
  }
}
