"use client";

import { useTranslations } from "next-intl";
import { useEffect, useRef } from "react";
import { useIsDark } from "@/lib/theme";
import { renderScene, SCENE_SIZE, type SceneName } from "./scene-engine";

export type { SceneName };

/**
 * A living scene of the pixel rail: `hero` (agents, the vault, your
 * systems), `vault`, `gateway` or `cloud`. The canvas is drawn at the
 * scene's natural size and scaled by CSS with crisp pixels, so give it a
 * width through `className` (a whole multiple of the natural width is
 * crispest). About 14 frames a second, paused off screen, one still frame
 * under reduced motion. It follows the site's theme; pass `dark` on a dark
 * band. `cloud` keeps its night sky and never inverts. The text alternative
 * comes from the catalogs (common.scenes) unless `label` replaces it.
 */
export function PixelScene({ name, className = "", style, dark, label }: { name: SceneName; className?: string; style?: React.CSSProperties; dark?: boolean; label?: string }) {
  const t = useTranslations("common.scenes");
  const ref = useRef<HTMLCanvasElement>(null);
  const pageDark = useIsDark();
  const { w, h } = SCENE_SIZE[name];
  useEffect(() => {
    const cv = ref.current;
    if (!cv) return;
    const off = document.createElement("canvas");
    // On a dark band the scene is drawn for a dark ground, whatever the page's theme.
    const drawDark = dark ?? (pageDark || !!cv.closest(".px-band"));
    const paint = (time: number) => renderScene(name, off, cv, time, drawDark);
    paint(1.2);
    if (window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return;
    const t0 = performance.now();
    let last = 0;
    let raf = 0;
    const step = (now: number) => {
      if (now - last >= 1000 / 14) {
        last = now;
        paint(1.2 + (now - t0) / 1000);
      }
      raf = requestAnimationFrame(step);
    };
    const run = (on: boolean) => {
      cancelAnimationFrame(raf);
      raf = on ? requestAnimationFrame(step) : 0;
    };
    const io = "IntersectionObserver" in window ? new IntersectionObserver((es) => run(es[es.length - 1].isIntersecting)) : null;
    if (io) io.observe(cv);
    else run(true);
    return () => {
      run(false);
      io?.disconnect();
    };
  }, [name, dark, pageDark]);
  return (
    <div role="img" aria-label={label ?? t(name)} className={className} style={{ lineHeight: 0, ...style }}>
      <canvas ref={ref} width={w} height={h} className="pixel block h-auto w-full" style={{ aspectRatio: `${w} / ${h}` }} />
    </div>
  );
}

/** The landing illustration of the first design: now the hero scene, `pixel` CSS pixels per pixel at most. */
export function Scene({ pixel = 3, className = "", style, label }: { pixel?: number; className?: string; style?: React.CSSProperties; label?: string }) {
  return <PixelScene name="hero" className={`max-w-full ${className}`} style={{ width: SCENE_SIZE.hero.w * pixel, ...style }} label={label} />;
}
