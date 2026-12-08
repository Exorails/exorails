"use client";

import { useCallback, useEffect, useRef, useState } from "react";

/** How often a list reloads while its page is open, and how often the page checks for something it is waiting for. */
export const CALM = 10_000;
export const FAST = 2_000;

/**
 * Runs `tick` every `every` ms while `active` and the tab is visible, and
 * once when the tab comes back; never two at a time.
 */
export function usePoll(tick: () => Promise<unknown> | void, every: number, active = true) {
  const latest = useRef(tick);
  useEffect(() => {
    latest.current = tick;
  });
  useEffect(() => {
    if (!active) return;
    let timer = 0;
    let running = false;
    let stopped = false;
    const run = async () => {
      if (running || stopped) return;
      running = true;
      try {
        await latest.current();
      } catch {
        // The next tick tries again.
      } finally {
        running = false;
      }
    };
    const arm = () => {
      window.clearInterval(timer);
      timer = document.visibilityState === "visible" ? window.setInterval(run, every) : 0;
    };
    const onVisibility = () => {
      if (document.visibilityState === "visible") void run();
      arm();
    };
    arm();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      stopped = true;
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [active, every]);
}

/**
 * What the server rendered, kept fresh while the page is open: reloaded
 * every `every` ms (see usePoll) and on demand. A reload that fails keeps the
 * last answer, and one overtaken by a newer reload is dropped. Props a
 * server refresh brings replace what is held.
 */
export function useLive<T>(initial: T, load: () => Promise<T>, every: number): [T, () => Promise<void>] {
  const [held, setHeld] = useState({ from: initial, data: initial });
  if (held.from !== initial) setHeld({ from: initial, data: initial });
  const latest = useRef(load);
  useEffect(() => {
    latest.current = load;
  });
  const seq = useRef(0);
  const reload = useCallback(async () => {
    const mine = ++seq.current;
    try {
      const data = await latest.current();
      if (mine === seq.current) setHeld((h) => ({ from: h.from, data }));
    } catch {
      // Offline or a blip: what is shown stays until the next reload.
    }
  }, []);
  usePoll(reload, every);
  return [held.from === initial ? held.data : initial, reload];
}
