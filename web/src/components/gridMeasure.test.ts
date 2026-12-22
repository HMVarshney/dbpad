import { describe, expect, it } from "vitest";
import type { Column } from "../types";
import {
  autoFitColumnWidth, CELL_HORIZONTAL_PADDING, defaultColumnWidths, HEADER_CHROME_WIDTH, MAX_AUTOFIT_WIDTH,
  MAX_DEFAULT_WIDTH, MIN_DEFAULT_WIDTH, type TextMeasurer,
} from "./gridMeasure";

const CHARACTER_WIDTH = 8;
const fakeMeasurer: TextMeasurer = {
  measureCell: (text) => text.length * CHARACTER_WIDTH,
  measureHeaderName: (text) => text.length * CHARACTER_WIDTH,
  measureHeaderType: (text) => text.length * CHARACTER_WIDTH,
};
const textColumn = (name: string, type = "text"): Column => ({ name, type });

describe("default column widths", () => {
  it("fits the widest of header and content", () => {
    const rows = [["short"], ["a much longer value"]];
    const [width] = defaultColumnWidths([textColumn("n")], rows, fakeMeasurer);
    expect(width).toBe("a much longer value".length * CHARACTER_WIDTH + CELL_HORIZONTAL_PADDING);
    const [headerBound] = defaultColumnWidths([textColumn("a_rather_long_column_nam")], [["x"]], fakeMeasurer);
    expect(headerBound).toBe("a_rather_long_column_nam".length * CHARACTER_WIDTH + HEADER_CHROME_WIDTH);
  });

  it("is capped at 300 px and floored at 50 px", () => {
    expect(defaultColumnWidths([textColumn("n")], [["z".repeat(200)]], fakeMeasurer)[0]).toBe(MAX_DEFAULT_WIDTH);
    expect(MAX_DEFAULT_WIDTH).toBe(300);
    expect(defaultColumnWidths([{ name: "", type: "int4" }], [[1]], { ...fakeMeasurer, measureHeaderName: () => 0 })[0])
      .toBe(Math.max(MIN_DEFAULT_WIDTH, HEADER_CHROME_WIDTH));
    expect(MIN_DEFAULT_WIDTH).toBe(50);
  });

  it("only looks at the first page (500 rows)", () => {
    const rows: string[][] = Array.from({ length: 600 }, (_, rowIndex) => [rowIndex === 550 ? "z".repeat(30) : "ab"]);
    const [width] = defaultColumnWidths([textColumn("c")], rows, fakeMeasurer);
    expect(width).toBeLessThan(30 * CHARACTER_WIDTH);
  });

  it("measures the formatted text (<null>, ISO timestamps), not the raw value", () => {
    const [nullWidth] = defaultColumnWidths([textColumn("c")], [[null]], fakeMeasurer);
    expect(nullWidth).toBe(Math.max("<null>".length * CHARACTER_WIDTH + CELL_HORIZONTAL_PADDING, "c".length * CHARACTER_WIDTH + HEADER_CHROME_WIDTH));
  });

  it("counts the type in the header only when shown", () => {
    const column = textColumn("id", "timestamp with time zone");
    const withoutType = defaultColumnWidths([column], [["1"]], fakeMeasurer, false)[0];
    const withType = defaultColumnWidths([column], [["1"]], fakeMeasurer, true)[0];
    expect(withType).toBeGreaterThan(withoutType);
  });

  it("reserves a full timestamp for an empty temporal column", () => {
    const [width] = defaultColumnWidths([{ name: "t", type: "timestamptz" }], [], fakeMeasurer);
    expect(width).toBeGreaterThanOrEqual(MAX_DEFAULT_WIDTH - 40);
  });
});

describe("auto-fit (double-click)", () => {
  it("may exceed the default cap, up to 800 px", () => {
    expect(autoFitColumnWidth(textColumn("n"), 0, [["z".repeat(60)]], fakeMeasurer)).toBe(60 * CHARACTER_WIDTH + CELL_HORIZONTAL_PADDING);
    expect(autoFitColumnWidth(textColumn("n"), 0, [["z".repeat(250)]], fakeMeasurer)).toBe(MAX_AUTOFIT_WIDTH);
  });
});
