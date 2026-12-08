"use client";

import { useSyncExternalStore } from "react";

/**
 * The colour scheme of the public site: "auto" follows the system, "light"
 * and "dark" are stamped on <html data-theme> and remembered per browser.
 * The console stays light.
 */
export type Theme = "auto" | "light" | "dark";

const KEY = "exorails-theme";
const listeners = new Set<() => void>();

export function readTheme(): Theme {
  try {
    const t = localStorage.getItem(KEY);
    return t === "light" || t === "dark" ? t : "auto";
  } catch {
    return "auto";
  }
}

export function applyTheme(t: Theme) {
  const root = document.documentElement;
  if (t === "auto") delete root.dataset.theme;
  else root.dataset.theme = t;
  try {
    localStorage.setItem(KEY, t);
  } catch {
    // private window: the choice lasts for the page
  }
  listeners.forEach((l) => l());
}

function subscribe(cb: () => void) {
  listeners.add(cb);
  const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
  mq?.addEventListener?.("change", cb);
  return () => {
    listeners.delete(cb);
    mq?.removeEventListener?.("change", cb);
  };
}

export function useTheme(): Theme {
  return useSyncExternalStore(subscribe, readTheme, () => "auto");
}

/** Tells the hooks the page's scheme changed (the public site marked itself). */
export function themeChanged() {
  listeners.forEach((l) => l());
}

/**
 * Whether the page currently renders dark: only the public site does
 * (html[data-scheme="site"], with a dark choice or a dark system). The
 * console stays light whatever the system or a choice made on the site:
 * the mark and wordmark drawn for a dark page vanished on its white.
 */
export function useIsDark(): boolean {
  return useSyncExternalStore(
    subscribe,
    () => {
      const root = document.documentElement;
      if (root.dataset.scheme !== "site") return false;
      const t = root.dataset.theme;
      if (t === "dark") return true;
      if (t === "light") return false;
      return !!window.matchMedia?.("(prefers-color-scheme: dark)").matches;
    },
    () => false,
  );
}
