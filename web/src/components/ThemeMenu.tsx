import { SunMoon } from "lucide-preact";
import { setThemeMode, themeMode, type ThemeMode } from "../state/theme";
import { showButtonMenu } from "./explorer/ContextMenu";

const THEME_OPTIONS: { mode: ThemeMode; label: string }[] = [
  { mode: "system", label: "Follow system" }, { mode: "light", label: "Light" }, { mode: "dark", label: "Dark" },
];

export function ThemeMenu() {
  return (
    <button
      class="btn !p-1" data-testid="theme-menu" title="Theme" aria-label="Theme"
      onClick={(mouseEvent) => showButtonMenu(mouseEvent, THEME_OPTIONS.map((option) => ({
        label: `${option.mode === themeMode.peek() ? "✓" : "\u2003"} ${option.label}`,
        onSelect: () => setThemeMode(option.mode),
      })))}
    >
      <SunMoon size={14} />
    </button>
  );
}
