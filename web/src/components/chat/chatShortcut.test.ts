import { describe, expect, it } from "vitest";
import { isChatShortcut, type ChatShortcutFields } from "./chatShortcut";

const keyEvent = (overrides: Partial<ChatShortcutFields>): ChatShortcutFields => ({
  key: "l", metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...overrides,
});

describe("chat shortcut", () => {
  it("is Cmd+L on macOS and Ctrl+L elsewhere", () => {
    expect(isChatShortcut(keyEvent({ metaKey: true }), true)).toBe(true);
    expect(isChatShortcut(keyEvent({ ctrlKey: true }), true)).toBe(false);
    expect(isChatShortcut(keyEvent({ ctrlKey: true }), false)).toBe(true);
    expect(isChatShortcut(keyEvent({ metaKey: true }), false)).toBe(false);
  });

  it("leaves the format and select-matches shortcuts alone", () => {
    expect(isChatShortcut(keyEvent({ metaKey: true, altKey: true }), true)).toBe(false);
    expect(isChatShortcut(keyEvent({ metaKey: true, shiftKey: true }), true)).toBe(false);
  });
});
