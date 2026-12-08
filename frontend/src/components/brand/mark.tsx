"use client";

import { useEffect, useRef } from "react";
import type { MarkAPI } from "@/lib/exorails-mark";
import { useIsDark } from "@/lib/theme";

let markLoading: Promise<MarkAPI> | null = null;
export function loadMark(): Promise<MarkAPI> {
  if (typeof window === "undefined") return Promise.reject(new Error("server"));
  if (window.ExorailsMark) return Promise.resolve(window.ExorailsMark);
  if (!markLoading) markLoading = import("@/lib/exorails-mark.js").then(() => window.ExorailsMark as MarkAPI);
  return markLoading;
}

/** The canvas size the generator draws at pixel unit u (its fixed frame), so the page does not move when it lands. */
function frame(u: number): { w: number; h: number } {
  return { w: Math.ceil(10.25 * u + 2), h: Math.ceil(11.8 * u + 2) };
}

/**
 * The mark: an isometric block, three tools on top and a fourth being
 * added, one blue rail leaving it. `u` is the pixel unit and `scale` the CSS
 * size of a pixel: the nav draws u = 4 at half scale (about 21 px wide), a
 * hero u = 9 at full scale. It animates unless asked not to, or when the
 * visitor prefers reduced motion.
 */
export function Mark({ u = 4, scale = 0.5, animate = true, dark, phase = 0, className = "" }: { u?: number; scale?: number; animate?: boolean; dark?: boolean; phase?: number; className?: string }) {
  const ref = useRef<HTMLCanvasElement>(null);
  const isDark = useIsDark();
  const drawDark = dark ?? isDark;
  useEffect(() => {
    const cv = ref.current;
    if (!cv) return;
    let alive = true;
    loadMark().then((api) => {
      if (!alive) return;
      const reduce = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
      const o = { u, scale, dark: drawDark, phase };
      if (animate && !reduce) api.animate(cv, o);
      else {
        api.stop(cv);
        api.draw(cv, o);
      }
    });
    return () => {
      alive = false;
      window.ExorailsMark?.stop(cv);
    };
  }, [u, scale, animate, drawDark, phase]);
  const { w, h } = frame(u);
  return <canvas ref={ref} width={w} height={h} className={`pixel block flex-none ${className}`} style={{ width: w * scale, height: h * scale }} aria-hidden="true" />;
}

/** The 5×7 pixel wordmark, EXORAILS by default. Scale 2 is the nav (14 px tall). */
export function Wordmark({ text = "EXORAILS", scale = 2, dark, className = "" }: { text?: string; scale?: number; dark?: boolean; className?: string }) {
  const ref = useRef<HTMLCanvasElement>(null);
  const isDark = useIsDark();
  const drawDark = dark ?? isDark;
  const w = text.length * 6 - 1;
  useEffect(() => {
    const cv = ref.current;
    if (!cv) return;
    let alive = true;
    loadMark().then((api) => {
      if (alive) api.word(cv, text, { scale, dark: drawDark });
    });
    return () => {
      alive = false;
    };
  }, [text, scale, drawDark]);
  return <canvas ref={ref} width={w} height={7} role="img" aria-label={text.charAt(0) + text.slice(1).toLowerCase()} className={`pixel block ${className}`} style={{ width: w * scale, height: 7 * scale }} />;
}

/** Mark + wordmark, as used in every nav. */
export function Lockup({ dark, animate = true }: { dark?: boolean; animate?: boolean }) {
  return (
    <span className="inline-flex items-center gap-2.5">
      <Mark dark={dark} animate={animate} />
      <Wordmark dark={dark} />
    </span>
  );
}
