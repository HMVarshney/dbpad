import { describe, expect, it } from "vitest";
import { isFormatShortcut, type ShortcutKeyFields } from "./formatShortcut";

// On macOS, Option+L reports key "¬"; only the physical `code` is reliable.
function keyEvent(overrides: Partial<ShortcutKeyFields> & { key?: string }): ShortcutKeyFields {
  return { metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, code: "KeyL", ...overrides };
}

describe("format shortcut", () => {
  it("matches Cmd+Option+L by physical key, even though macOS reports key '¬'", () => {
    expect(isFormatShortcut(keyEvent({ metaKey: true, altKey: true }))).toBe(true);
  });
  it("matches Ctrl+Alt+L", () => {
    expect(isFormatShortcut(keyEvent({ ctrlKey: true, altKey: true, key: "l" }))).toBe(true);
  });
  it("ignores Cmd+L, Option+L, Shift variants and other keys", () => {
    expect(isFormatShortcut(keyEvent({ metaKey: true, key: "l" }))).toBe(false);
    expect(isFormatShortcut(keyEvent({ altKey: true }))).toBe(false);
    expect(isFormatShortcut(keyEvent({ metaKey: true, altKey: true, shiftKey: true }))).toBe(false);
    expect(isFormatShortcut(keyEvent({ metaKey: true, altKey: true, code: "KeyK" }))).toBe(false);
  });
});
