import type { CellValue } from "../types";

/** Above this a column is mostly unique, so sharing saves nothing. */
export const MAX_SHARED_TEXTS_PER_COLUMN = 1000;

/** Makes equal texts of a column share one string; use one per result stream. */
export function createTextSharer(): (row: CellValue[]) => void {
  // null = mostly unique, skipped
  const textsByColumn: (Map<string, string> | null)[] = [];
  return (row) => {
    for (let columnIndex = 0; columnIndex < row.length; columnIndex++) {
      const cellValue = row[columnIndex];
      if (typeof cellValue !== "string") continue;
      const knownTexts = (textsByColumn[columnIndex] === undefined ? (textsByColumn[columnIndex] = new Map()) : textsByColumn[columnIndex]);
      if (knownTexts === null) continue;
      const knownText = knownTexts.get(cellValue);
      if (knownText !== undefined) row[columnIndex] = knownText;
      else if (knownTexts.size >= MAX_SHARED_TEXTS_PER_COLUMN) textsByColumn[columnIndex] = null;
      else knownTexts.set(cellValue, cellValue);
    }
  };
}
