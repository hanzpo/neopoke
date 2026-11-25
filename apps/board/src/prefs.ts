import { useSyncExternalStore } from "react";

/** How this browser shows the site: theme, the sidebar, panel widths. Kept per device,
 *  since a phone and a laptop want different ones. */
export type Prefs = {
  theme: "system" | "dark" | "light";
  sidebar: boolean;
  widths: Record<string, number>;
};

export type ResolvedTheme = "dark" | "light";

const KEY = "prefs";
const DEFAULT: Prefs = { theme: "system", sidebar: true, widths: {} };

let current: Prefs = read();
const listeners = new Set<() => void>();

function read(): Prefs {
  try {
    return { ...DEFAULT, ...JSON.parse(localStorage.getItem(KEY) ?? "{}") };
  } catch {
    return DEFAULT;
  }
}

const dark = matchMedia("(prefers-color-scheme: dark)");

export function resolvedTheme(): ResolvedTheme {
  return current.theme === "system" ? (dark.matches ? "dark" : "light") : current.theme;
}

export function applyTheme() {
  const t = resolvedTheme();
  document.documentElement.dataset.theme = t;
  const computed = getComputedStyle(document.documentElement).getPropertyValue("--surface-app").trim();
  const fallback = t === "dark" ? "#100f0d" : "#ebe2cf";
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", computed || fallback);
}

export function setPrefs(change: Partial<Prefs> | ((p: Prefs) => Partial<Prefs>)) {
  current = { ...current, ...(typeof change === "function" ? change(current) : change) };
  try {
    localStorage.setItem(KEY, JSON.stringify(current));
  } catch {}
  applyTheme();
  listeners.forEach((l) => l());
}

export function usePrefs(): Prefs {
  return useSyncExternalStore(
    (l) => (listeners.add(l), () => listeners.delete(l)),
    () => current,
  );
}

export function useResolvedTheme(): ResolvedTheme {
  return useSyncExternalStore(
    (l) => (listeners.add(l), () => listeners.delete(l)),
    resolvedTheme,
  );
}

dark.addEventListener("change", () => {
  applyTheme();
  listeners.forEach((l) => l());
});
