/** Everything that differs between macOS and other systems. Components ask here, never `navigator.platform`. */
export const isMac = typeof navigator !== "undefined" && navigator.platform.includes("Mac");

/** Prefix of a Cmd (macOS) / Ctrl shortcut in tooltips: "⌘" or "Ctrl+". */
export const modifierLabel = isMac ? "⌘" : "Ctrl+";
export const shiftLabel = isMac ? "⇧" : "Shift+";
export const formatShortcutLabel = isMac ? "⌥⌘L" : "Ctrl+Alt+L";
export const linkClickLabel = isMac ? "⌘-click" : "Ctrl+click";
