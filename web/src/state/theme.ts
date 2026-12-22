/** Light / dark theme: the user's choice, or the system's. The colours are in theme.css. */
import { effect, signal } from "@preact/signals";
import { setWindowTheme } from "../api";

export type ThemeMode = "system" | "light" | "dark";
export type Theme = "light" | "dark";

const STORAGE_KEY = "dbpad.theme";

export function parseThemeMode(storedText: string | null): ThemeMode {
  return storedText === "light" || storedText === "dark" ? storedText : "system";
}

export function resolveTheme(themeMode: ThemeMode, systemIsLight: boolean): Theme {
  if (themeMode !== "system") return themeMode;
  return systemIsLight ? "light" : "dark";
}

export const themeMode = signal<ThemeMode>("system");

export function setThemeMode(newMode: ThemeMode): void {
  themeMode.value = newMode;
  try { localStorage.setItem(STORAGE_KEY, newMode); } catch { /* not remembered */ }
}

/** Call once, before the first render. */
export function installTheme(): void {
  try { themeMode.value = parseThemeMode(localStorage.getItem(STORAGE_KEY)); } catch { /* keep "system" */ }
  const systemLight = window.matchMedia("(prefers-color-scheme: light)");
  const systemIsLight = signal(systemLight.matches);
  systemLight.addEventListener("change", (changeEvent) => { systemIsLight.value = changeEvent.matches; });
  effect(() => {
    const theme = resolveTheme(themeMode.value, systemIsLight.value);
    document.documentElement.dataset.theme = theme;
    // the native title bar is painted by the window, not by the page
    void setWindowTheme(theme).catch(() => { /* only the title bar keeps its colour */ });
  });
}
