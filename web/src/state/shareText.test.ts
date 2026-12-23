import { describe, expect, it } from "vitest";
import type { CellValue } from "../types";
import { createTextSharer, MAX_SHARED_TEXTS_PER_COLUMN } from "./shareText";

describe("createTextSharer", () => {
  it("never changes a value, whatever its type", () => {
    const shareText = createTextSharer();
    const rows: CellValue[][] = [["open", 1, null, true, ""], ["open", 2, null, false, ""], ["paid", 1, "x", null, " open"]];
    const expected = structuredClone(rows);
    rows.forEach(shareText);
    expect(rows).toEqual(expected);
  });
  it("stays correct before, at and after the point where a column gives up", () => {
    const shareText = createTextSharer();
    for (let rowIndex = 0; rowIndex < MAX_SHARED_TEXTS_PER_COLUMN * 2; rowIndex++) {
      const row: CellValue[] = [`id-${rowIndex}`, `status-${rowIndex % 3}`];
      shareText(row);
      expect(row).toEqual([`id-${rowIndex}`, `status-${rowIndex % 3}`]);
    }
  });
});
