import type { CellValue } from "../types";

const DISPLAY_LIMIT = 300;
const NUMERIC_TYPE_PATTERN = /int|float|numeric|decimal|double|real|serial|money|number/i;
const TEMPORAL_COLUMN_PATTERN = /(^|[^a-z])(timestamp|date|datetime|time)/i;
/** Server-side hex form of binary values (`\x…`), see CLAUDE.md "Conventions". */
const SERVER_HEX_PATTERN = /^\\x(?:[0-9a-fA-F]{2})*$/;
const BINARY_COLUMN_PATTERN = /bytea|blob|binary|string/i;
const TIMESTAMP_PATTERN = /^(\d{4}-\d{2}-\d{2})[T ](\d{2}:\d{2}:\d{2}(?:\.\d+)?)(Z|[+-]\d{2}(?::?\d{2})?)?$/;

export const NULL_TEXT = "<null>";

export function isNumericColumn(columnType: string): boolean {
  return NUMERIC_TYPE_PATTERN.test(columnType);
}

export type CellKind = "null" | "empty" | "number" | "boolean" | "text" | "json" | "binary" | "temporal";

export interface FormattedCell {
  text: string;
  kind: CellKind;
}

function truncated(fullText: string): string {
  return fullText.length > DISPLAY_LIMIT ? fullText.slice(0, DISPLAY_LIMIT) + "…" : fullText;
}

/** One-line JSON in Postgres's text style: a space after `:` and `,` outside strings (`{"a": 1, "b": [1, 2]}`). */
export function spacedJson(jsonValue: unknown): string {
  const compactText = JSON.stringify(jsonValue);
  let spacedText = "";
  let insideString = false;
  // only the visible prefix is spaced (the caller truncates at DISPLAY_LIMIT)
  for (let characterIndex = 0; characterIndex < compactText.length && spacedText.length <= DISPLAY_LIMIT; characterIndex++) {
    const character = compactText[characterIndex];
    spacedText += character;
    if (insideString) {
      if (character === "\\") spacedText += compactText[++characterIndex];
      else if (character === "\"") insideString = false;
    } else if (character === "\"") {
      insideString = true;
    } else if (character === ":" || character === ",") {
      spacedText += " ";
    }
  }
  return spacedText;
}

/** `2026-12-19T14:47:57.123456+05:30` / `… 14:47:57+00` → `2026-12-19 14:47:57.123456 +05:30` (fraction kept as sent). */
export function formatTimestampText(timestampText: string): string | undefined {
  const match = TIMESTAMP_PATTERN.exec(timestampText);
  if (!match) return undefined;
  const [, datePart, timePart, offsetPart] = match;
  if (offsetPart === undefined) return `${datePart} ${timePart}`;
  if (offsetPart === "Z") return `${datePart} ${timePart} +00:00`;
  const offsetDigits = offsetPart.slice(1).replace(":", "");
  const offsetHours = offsetDigits.slice(0, 2);
  const offsetMinutes = offsetDigits.length > 2 ? offsetDigits.slice(2) : "00";
  return `${datePart} ${timePart} ${offsetPart[0]}${offsetHours}:${offsetMinutes}`;
}

/** What a grid cell shows (DataGrip style) and which colour class family it belongs to. Truncated; CSS adds the ellipsis for width. */
export function formatCell(cellValue: CellValue, columnType: string): FormattedCell {
  if (cellValue === null) return { text: NULL_TEXT, kind: "null" };
  if (typeof cellValue === "boolean") return { text: cellValue ? "true" : "false", kind: "boolean" };
  if (typeof cellValue === "number") return { text: String(cellValue), kind: "number" };
  if (typeof cellValue === "object") return { text: truncated(spacedJson(cellValue)), kind: "json" };
  if (cellValue === "") return { text: "", kind: "empty" };
  if (BINARY_COLUMN_PATTERN.test(columnType) && SERVER_HEX_PATTERN.test(cellValue)) {
    return { text: truncated("0x" + cellValue.slice(2)), kind: "binary" };
  }
  if (TEMPORAL_COLUMN_PATTERN.test(columnType)) {
    const timestampText = formatTimestampText(cellValue);
    if (timestampText !== undefined) return { text: timestampText, kind: "temporal" };
  }
  if (isNumericColumn(columnType)) return { text: truncated(cellValue), kind: "number" };
  return { text: truncated(cellValue), kind: "text" };
}

/** Plain short text of a value outside the grid (filter value lists): NULL stays `NULL`. */
export function displayText(cellValue: CellValue): string {
  return cellValue === null ? "NULL" : formatCell(cellValue, "").text;
}

/** Full text used for clipboard copy (TSV): NULL becomes empty, tabs/newlines are escaped. */
export function clipboardText(cellValue: CellValue): string {
  if (cellValue === null) return "";
  const fullText = typeof cellValue === "object" ? JSON.stringify(cellValue) : String(cellValue);
  // Fast path: most values need no escaping, and copies can span millions of cells.
  if (!/[\t\r\n]/.test(fullText)) return fullText;
  return fullText.replace(/\t/g, "\\t").replace(/\r?\n/g, "\\n");
}

/** Pretty text for the value viewer; `isJson` tells the viewer to use the JSON styling. */
export function viewerText(cellValue: CellValue): { text: string; isJson: boolean } {
  if (cellValue === null) return { text: NULL_TEXT, isJson: false };
  if (typeof cellValue === "object") return { text: JSON.stringify(cellValue, null, 2), isJson: true };
  if (typeof cellValue === "string") {
    const trimmedText = cellValue.trim();
    if (/^[{[]/.test(trimmedText)) {
      try {
        return { text: JSON.stringify(JSON.parse(trimmedText), null, 2), isJson: true };
      } catch {
        /* not JSON after all */
      }
    }
  }
  return { text: String(cellValue), isJson: false };
}
