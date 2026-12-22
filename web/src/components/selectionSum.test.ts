import { describe, expect, it } from "vitest";
import { sumLabel, sumOfSelection } from "./selectionSum";

const columns = [{ name: "id", type: "int8" }, { name: "amount", type: "numeric" }, { name: "name", type: "text" }];
const rows = [[1, "2.5", "a"], [2, null, "b"], [3, "4", "c"]];

describe("sumOfSelection", () => {
  it("sums numbers and numeric strings, ignoring NULL", () => {
    expect(sumOfSelection(rows, columns, { firstRow: 0, lastRow: 2, firstColumn: 0, lastColumn: 1 })).toBe(12.5);
  });
  it("is undefined for one cell, text cells or empty selections", () => {
    expect(sumOfSelection(rows, columns, { firstRow: 0, lastRow: 0, firstColumn: 0, lastColumn: 0 })).toBeUndefined();
    expect(sumOfSelection(rows, columns, { firstRow: 0, lastRow: 1, firstColumn: 0, lastColumn: 2 })).toBeUndefined();
    expect(sumOfSelection(rows, columns, { firstRow: 1, lastRow: 1, firstColumn: 1, lastColumn: 1 })).toBeUndefined();
  });
  it("formats", () => {
    expect(sumLabel(12.5)).toBe("SUM: 12.5");
  });
});
