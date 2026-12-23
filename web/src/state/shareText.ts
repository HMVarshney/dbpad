import type { CellValue } from "../types";

/** A column with more distinct texts than this is mostly unique: sharing would cost time and save nothing. */
export const MAX_SHARED_TEXTS_PER_COLUMN = 1000;

/**
 * JSON.parse makes a new string for every cell, so a status or city column holds the same text once per row.
 * The returned function makes equal texts of a column point at one string. Use one per result stream.
 */
export function createTextSharer(): (row: CellValue[]) => void {
  // null = the column turned out to be mostly unique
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
