import type { CellValue, Column } from "../types";
import { isNumericColumn } from "./cellFormat";
import type { SelectionRectangle } from "./gridSelection";

/** Selections larger than this are not summed (the sum is recomputed on every selection change). */
const MAX_SUMMED_CELLS = 50_000;

/**
 * DataGrip's `SUM: n` for a selection of numbers: the sum of the loaded cells in the rectangle, ignoring NULLs;
 * undefined when the selection is a single cell, too large, has no numbers or holds any non-numeric value.
 */
export function sumOfSelection(
  rows: readonly CellValue[][], columns: readonly Column[], rectangle: SelectionRectangle,
): number | undefined {
  const rowCount = rectangle.lastRow - rectangle.firstRow + 1;
  const columnCount = rectangle.lastColumn - rectangle.firstColumn + 1;
  if (rowCount * columnCount < 2 || rowCount * columnCount > MAX_SUMMED_CELLS) return undefined;
  let sum = 0;
  let numberCount = 0;
  for (let rowIndex = rectangle.firstRow; rowIndex <= rectangle.lastRow; rowIndex++) {
    const row = rows[rowIndex];
    if (!row) continue; // a pending new row
    for (let columnIndex = rectangle.firstColumn; columnIndex <= rectangle.lastColumn; columnIndex++) {
      const cellValue = row[columnIndex];
      if (cellValue === null || cellValue === undefined) continue;
      let numericValue: number;
      if (typeof cellValue === "number") numericValue = cellValue;
      else if (typeof cellValue === "string" && isNumericColumn(columns[columnIndex]?.type ?? "") && cellValue.trim() !== "") numericValue = Number(cellValue);
      else return undefined;
      if (!Number.isFinite(numericValue)) return undefined;
      sum += numericValue;
      numberCount++;
    }
  }
  return numberCount === 0 ? undefined : sum;
}

export function sumLabel(sum: number): string {
  return `SUM: ${sum.toLocaleString(undefined, { maximumFractionDigits: 6 })}`;
}
