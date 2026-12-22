import { describe, expect, it, vi } from "vitest";

vi.mock("../api", () => ({ setWindowTheme: () => Promise.resolve() }));
const { parseThemeMode, resolveTheme } = await import("./theme");

describe("theme", () => {
  it("follows the system unless the user chose one", () => {
    expect(resolveTheme("system", true)).toBe("light");
    expect(resolveTheme("system", false)).toBe("dark");
    expect(resolveTheme("dark", true)).toBe("dark");
    expect(resolveTheme("light", false)).toBe("light");
  });

  it("treats a missing or unknown saved value as system", () => {
    expect([null, "", "blue"].map(parseThemeMode)).toEqual(["system", "system", "system"]);
    expect(parseThemeMode("light")).toBe("light");
  });
});
