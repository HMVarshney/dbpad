import { describe, expect, it } from "vitest";
import { formatCell, formatTimestampText, NULL_TEXT, spacedJson } from "./cellFormat";

describe("formatCell", () => {
  it("shows NULL as <null> and the empty string as nothing, with different kinds", () => {
    expect(formatCell(null, "text")).toEqual({ text: NULL_TEXT, kind: "null" });
    expect(NULL_TEXT).toBe("<null>");
    expect(formatCell("", "text")).toEqual({ text: "", kind: "empty" });
  });

  it("marks numbers (JSON numbers and numeric-typed strings) as numbers", () => {
    expect(formatCell(42, "int4")).toEqual({ text: "42", kind: "number" });
    expect(formatCell("12345678901234567890", "numeric")).toEqual({ text: "12345678901234567890", kind: "number" });
    expect(formatCell("abc", "text").kind).toBe("text");
  });

  it("shows booleans as true/false", () => {
    expect(formatCell(true, "bool")).toEqual({ text: "true", kind: "boolean" });
    expect(formatCell(false, "bool")).toEqual({ text: "false", kind: "boolean" });
  });

  it("formats timestamps DataGrip-style and keeps the server's precision", () => {
    expect(formatCell("2026-12-19T14:47:57.123000+05:30", "timestamptz").text).toBe("2026-12-19 14:47:57.123000 +05:30");
    expect(formatCell("2026-01-01 00:00:00+00", "timestamptz").text).toBe("2026-01-01 00:00:00 +00:00");
    expect(formatCell("2026-01-01T00:00:00.5Z", "DateTime64(3)").text).toBe("2026-01-01 00:00:00.5 +00:00");
    expect(formatCell("2026-01-01 10:00:00", "timestamp")).toEqual({ text: "2026-01-01 10:00:00", kind: "temporal" });
    expect(formatCell("2026-01-01", "date").text).toBe("2026-01-01");
    expect(formatTimestampText("not a timestamp")).toBeUndefined();
    // text columns are never reformatted
    expect(formatCell("2026-01-01T00:00:00Z", "text").text).toBe("2026-01-01T00:00:00Z");
  });

  it("renders JSON and arrays on one line, truncated", () => {
    expect(formatCell({ a: 1, b: [1, 2] }, "jsonb")).toEqual({ text: '{"a": 1, "b": [1, 2]}', kind: "json" });
    expect(formatCell([1, 2, 3], "_int4").text).toBe("[1, 2, 3]");
    const longText = formatCell({ big: "x".repeat(500) }, "jsonb").text;
    expect(longText.length).toBe(301);
    expect(longText.endsWith("…")).toBe(true);
  });

  it("truncates long text", () => {
    expect(formatCell("y".repeat(400), "text").text).toBe("y".repeat(300) + "…");
  });

  it("shows binary as 0x hex", () => {
    expect(formatCell("\\xdeadbeef", "bytea")).toEqual({ text: "0xdeadbeef", kind: "binary" });
    expect(formatCell("\\x", "bytea").text).toBe("0x");
    // a text column that merely looks like hex is left alone
    expect(formatCell("\\xdeadbeef", "text").text).toBe("\\xdeadbeef");
  });
});

describe("spacedJson", () => {
  it("adds a space after : and , but never inside strings", () => {
    expect(spacedJson({ account_id: "9a:27, x", x: 1, list: [1, { y: null }] }))
      .toBe('{"account_id": "9a:27, x", "x": 1, "list": [1, {"y": null}]}');
    expect(spacedJson({ quote: "a\"b:c,d" })).toBe('{"quote": "a\\"b:c,d"}');
  });
});
