import { describe, expect, it } from "vitest";
import { buildWritePreview, MAX_PREVIEW_CHARS } from "./writePreview";

describe("buildWritePreview", () => {
  it("shows a single statement as it is", () => {
    expect(buildWritePreview([{ number: 1, text: "\nDROP TABLE t " }])).toBe("DROP TABLE t");
  });

  it("numbers several statements by their place in the run", () => {
    expect(buildWritePreview([{ number: 2, text: "DROP TABLE a" }, { number: 5, text: "DROP TABLE b" }]))
      .toBe("-- #2\nDROP TABLE a\n\n-- #5\nDROP TABLE b");
  });

  it("cuts a huge statement and says how much is hidden", () => {
    const preview = buildWritePreview([{ number: 1, text: "x".repeat(MAX_PREVIEW_CHARS + 1500) }]);
    expect(preview.endsWith("\n… 1,500 more characters not shown")).toBe(true);
  });
});
