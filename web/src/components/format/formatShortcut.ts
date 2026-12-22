/** True for Cmd+Option+L (Ctrl+Alt+L elsewhere) by physical key: on macOS Option+L types "¬", so `event.key` can't be used. */
export type ShortcutKeyFields = Pick<KeyboardEvent, "metaKey" | "ctrlKey" | "altKey" | "shiftKey" | "code">;

export function isFormatShortcut(keyboardEvent: ShortcutKeyFields): boolean {
  const commandOrControl = keyboardEvent.metaKey || keyboardEvent.ctrlKey;
  return commandOrControl && keyboardEvent.altKey && !keyboardEvent.shiftKey && keyboardEvent.code === "KeyL";
}
