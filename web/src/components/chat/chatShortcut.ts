export type ChatShortcutFields = Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "altKey" | "shiftKey">;

/** Cmd+L on macOS, Ctrl+L elsewhere. Ctrl+L on macOS stays the editor's "select line". */
export function isChatShortcut(keyboardEvent: ChatShortcutFields, onMac: boolean): boolean {
  const hasModifier = onMac ? keyboardEvent.metaKey && !keyboardEvent.ctrlKey : keyboardEvent.ctrlKey && !keyboardEvent.metaKey;
  return hasModifier && !keyboardEvent.altKey && !keyboardEvent.shiftKey && keyboardEvent.key.toLowerCase() === "l";
}
