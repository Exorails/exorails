"use client";

import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";
import { Pix } from "./pix";

/** "ok" leads the message with the pixel check, "bad" with the warning; without a tone, a plain blue square. */
export type ToastTone = "ok" | "bad";
type ToastCtx = { toast: (msg: string, tone?: ToastTone) => void };
const Ctx = createContext<ToastCtx>({ toast: () => {} });

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [shown, setShown] = useState<{ msg: string; tone?: ToastTone } | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const toast = useCallback((msg: string, tone?: ToastTone) => {
    setShown({ msg, tone });
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => setShown(null), 2600);
  }, []);
  useEffect(() => () => {
    if (timer.current) clearTimeout(timer.current);
  }, []);
  return (
    <Ctx.Provider value={{ toast }}>
      {children}
      {shown && (
        // Bottom right, clear of the chat button that sits in the corner.
        <div role="status" className="px-toast fixed bottom-7 right-[88px] z-30 max-w-[min(420px,calc(100vw-108px))]">
          <Pix name={shown.tone === "ok" ? "check" : shown.tone === "bad" ? "warn" : "packet"} />
          <span className="min-w-0">{shown.msg}</span>
        </div>
      )}
    </Ctx.Provider>
  );
}

export function useToast() {
  return useContext(Ctx).toast;
}
