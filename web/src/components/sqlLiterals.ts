import type { CellValue } from "../types";
import type { SqlDialect } from "./columnFilters";

/**
 * Renders values as SQL literal text. Column filters, foreign-key navigation and the filter migration put values
 * straight into the WHERE text, so everything here is safety-critical: a value can never end a literal early.
 *
 * Postgres assumes `standard_conforming_strings = on` (the default since 9.1): inside '…' a backslash is an ordinary
 * character and only `'` is doubled. Values with a line break use the `E'…'` form instead (see `stringLiteral`).
 * ClickHouse reads backslash escapes in every string literal, so `\` and `'` are backslash-escaped.
 */

/** Decimal numbers only (no sign prefix other than `-`, no leading zeros, no `+`, no hex, no NaN/Infinity). */
export const STRICT_NUMBER_PATTERN = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/;

const POSTGRES_NUMERIC_TYPE_PATTERN =
  /^(?:smallint|integer|bigint|int[248]?|serial[248]?|smallserial|bigserial|numeric|decimal|real|double precision|float[48]?|oid)(?:\s*\([\d\s,]*\))?$/i;
const CLICKHOUSE_NUMERIC_TYPE_PATTERN = /^(?:U?Int(?:8|16|32|64|128|256)|Float(?:32|64)|BFloat16|Decimal(?:32|64|128|256)?(?:\([\d\s,]*\))?)$/;
const CLICKHOUSE_WRAPPER_PATTERN = /^(?:Nullable|LowCardinality)\((.*)\)$/;

function clickHouseBareType(columnType: string): string {
  let bareType = columnType.trim();
  for (let match = CLICKHOUSE_WRAPPER_PATTERN.exec(bareType); match; match = CLICKHOUSE_WRAPPER_PATTERN.exec(bareType)) {
    bareType = match[1].trim();
  }
  return bareType;
}

/** Integer, float and decimal columns: their values may be written without quotes. */
export function isNumericColumnType(columnType: string, dialect: SqlDialect): boolean {
  if (dialect === "postgres") return POSTGRES_NUMERIC_TYPE_PATTERN.test(columnType.trim());
  return CLICKHOUSE_NUMERIC_TYPE_PATTERN.test(clickHouseBareType(columnType));
}

function isBooleanColumnType(columnType: string, dialect: SqlDialect): boolean {
  if (dialect === "postgres") return /^bool(?:ean)?$/i.test(columnType.trim());
  return clickHouseBareType(columnType) === "Bool";
}

const CLICKHOUSE_ESCAPES: Readonly<Record<string, string>> = { "\\": "\\\\", "'": "\\'", "\n": "\\n", "\r": "\\r", "\0": "\\0" };

/**
 * A quoted string literal. Postgres: `'…'` with `'` doubled; text containing a line break becomes `E'…'` with
 * `\`, `'`, CR and LF escaped, so the WHERE text stays on one line (a one-line input would otherwise drop the break).
 * ClickHouse: `'…'` with backslash escapes.
 */
export function stringLiteral(text: string, dialect: SqlDialect): string {
  if (dialect === "clickhouse") return `'${text.replace(/[\\'\n\r\0]/g, (character) => CLICKHOUSE_ESCAPES[character])}'`;
  if (/[\n\r]/.test(text)) {
    return `E'${text.replace(/[\\'\n\r]/g, (character) => (character === "'" ? "''" : CLICKHOUSE_ESCAPES[character]))}'`;
  }
  return `'${text.replace(/'/g, "''")}'`;
}

function clickHouseCompositeKind(columnType: string): "map" | "array" | "tuple" | null {
  const bareType = clickHouseBareType(columnType);
  if (bareType.startsWith("Map(")) return "map";
  if (bareType.startsWith("Array(")) return "array";
  if (bareType.startsWith("Tuple(")) return "tuple";
  return null;
}

function clickHouseLiteralOfJson(parsedJson: unknown, asTuple: boolean): string {
  if (parsedJson === null) return "NULL";
  if (typeof parsedJson === "string") return stringLiteral(parsedJson, "clickhouse");
  if (Array.isArray(parsedJson)) {
    const items = parsedJson.map((item: unknown) => clickHouseLiteralOfJson(item, false)).join(",");
    return asTuple ? `(${items})` : `[${items}]`;
  }
  if (typeof parsedJson === "object") {
    const entries = Object.entries(parsedJson).map(([key, entryValue]) => `${stringLiteral(key, "clickhouse")}:${clickHouseLiteralOfJson(entryValue, false)}`);
    return `{${entries.join(",")}}`;
  }
  return String(parsedJson);
}

/**
 * ClickHouse reads Map/Array/Tuple values from its own literal syntax, but the grid shows them as JSON.
 * The JSON text of such a column becomes an inline literal (`{'a':'b'}`, `['x','y']`, `(1,'z')`);
 * `null` when the column is not composite or the text is not a JSON object/array.
 */
export function clickHouseCompositeLiteral(valueText: string, columnType: string): string | null {
  const compositeKind = clickHouseCompositeKind(columnType);
  if (compositeKind === null || !/^\s*[[{]/.test(valueText)) return null;
  try {
    const parsedJson: unknown = JSON.parse(valueText);
    if (typeof parsedJson !== "object" || parsedJson === null) return null;
    return clickHouseLiteralOfJson(parsedJson, compositeKind === "tuple");
  } catch {
    return null;
  }
}

/** A value as the filter UI holds it (text), as a SQL literal for a column of `columnType`. Never NULL: callers use IS NULL. */
export function valueTextLiteral(valueText: string, columnType: string, dialect: SqlDialect): string {
  if (dialect === "clickhouse") {
    const compositeLiteral = clickHouseCompositeLiteral(valueText, columnType);
    if (compositeLiteral !== null) return compositeLiteral;
  }
  if (isNumericColumnType(columnType, dialect) && STRICT_NUMBER_PATTERN.test(valueText)) return valueText;
  if (isBooleanColumnType(columnType, dialect) && (valueText === "true" || valueText === "false")) return valueText;
  return stringLiteral(valueText, dialect);
}

/** The text form of a cell: JSON scalars as their text, objects and arrays as JSON text. */
export function cellValueText(cellValue: CellValue): string {
  return typeof cellValue === "object" && cellValue !== null ? JSON.stringify(cellValue) : String(cellValue);
}

/**
 * A cell value as a SQL literal. Finite JS numbers and booleans are bare; everything else goes through
 * `valueTextLiteral` (so a bigint or decimal string is bare only for a numeric column and a strict number).
 * `columnType` may be empty when unknown: strings are then always quoted, which both databases coerce.
 */
export function cellValueLiteral(cellValue: CellValue, columnType: string, dialect: SqlDialect): string {
  if (cellValue === null) return "NULL";
  if (typeof cellValue === "number") return Number.isFinite(cellValue) ? String(cellValue) : stringLiteral(String(cellValue), dialect);
  if (typeof cellValue === "boolean") return cellValue ? "true" : "false";
  return valueTextLiteral(cellValueText(cellValue), columnType, dialect);
}
