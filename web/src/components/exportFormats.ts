import type { CellValue } from "../types";

/**
 * Serializers for "Export data" (loaded rows) and "Copy as". The Go twin is internal/dataexport; both are tested
 * against the same golden files (internal/dataexport/testdata), so the output of the two scopes cannot drift.
 */
export type ExportFormat = "csv" | "tsv" | "json" | "jsonl" | "sql" | "markdown";
export type ExportDialect = "postgres" | "clickhouse";

export interface ExportOptions {
  format: ExportFormat;
  /** CSV/TSV: write NULL as \N instead of an empty field. */
  nullAsBackslashN: boolean;
  /** SQL INSERT target: `schema.table`, `table` or "" (= exported). */
  tableName: string;
  dialect: ExportDialect;
}

export const EXPORT_FORMATS: readonly { format: ExportFormat; label: string; extension: string }[] = [
  { format: "csv", label: "CSV", extension: "csv" },
  { format: "tsv", label: "TSV", extension: "tsv" },
  { format: "json", label: "JSON", extension: "json" },
  { format: "jsonl", label: "JSON Lines", extension: "jsonl" },
  { format: "sql", label: "SQL INSERT", extension: "sql" },
  { format: "markdown", label: "Markdown table", extension: "md" },
];

export function extensionOf(format: ExportFormat): string {
  return EXPORT_FORMATS.find((entry) => entry.format === format)?.extension ?? "txt";
}

function jsonText(cellValue: CellValue): string {
  return JSON.stringify(cellValue);
}

/** Plain text of a cell; null stays null. Containers become compact JSON. */
function cellText(cellValue: CellValue): string | null {
  if (cellValue === null) return null;
  if (typeof cellValue === "string") return cellValue;
  if (typeof cellValue === "number" || typeof cellValue === "boolean") return String(cellValue);
  return jsonText(cellValue);
}

function csvField(text: string): string {
  return /[",\r\n]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text;
}

function tsvText(text: string): string {
  if (!/[\t\r\n]/.test(text)) return text;
  return text.replace(/\t/g, "\\t").replace(/\r\n|\n|\r/g, "\\n");
}

function markdownText(text: string): string {
  return text.replace(/\|/g, "\\|").replace(/\r\n|\n|\r/g, "<br>");
}

function quoteIdentifier(name: string, dialect: ExportDialect): string {
  if (dialect === "clickhouse") return `\`${name.replace(/\\/g, "\\\\").replace(/`/g, "\\`")}\``;
  return `"${name.replace(/"/g, '""')}"`;
}

function qualifiedTable(tableName: string, dialect: ExportDialect): string {
  return (tableName === "" ? "exported" : tableName).split(".").map((part) => quoteIdentifier(part, dialect)).join(".");
}

function sqlLiteral(cellValue: CellValue, dialect: ExportDialect): string {
  const text = cellText(cellValue);
  if (text === null) return "NULL";
  if (typeof cellValue === "number" || typeof cellValue === "boolean") return text;
  if (dialect === "clickhouse") return `'${text.replace(/\\/g, "\\\\").replace(/'/g, "\\'")}'`;
  return `'${text.replace(/'/g, "''")}'`;
}

function objectText(columnNames: readonly string[], rowValues: readonly CellValue[]): string {
  // built by hand: a plain object would reorder integer-like column names
  return `{${columnNames.map((name, index) => `${JSON.stringify(name)}:${jsonText(rowValues[index] ?? null)}`).join(",")}}`;
}

/** Streams the serialized text as chunks (join them, or hand them to a Blob). */
export function serializeRows(
  columnNames: readonly string[], rows: readonly (readonly CellValue[])[], options: ExportOptions,
): string[] {
  const chunks: string[] = [];
  const nullText = options.nullAsBackslashN ? "\\N" : "";
  switch (options.format) {
    case "csv":
      chunks.push(`${columnNames.map(csvField).join(",")}\r\n`);
      for (const rowValues of rows) {
        chunks.push(`${columnNames.map((_name, index) => {
          const text = cellText(rowValues[index] ?? null);
          return text === null ? nullText : csvField(text);
        }).join(",")}\r\n`);
      }
      break;
    case "tsv":
      chunks.push(`${columnNames.map(tsvText).join("\t")}\n`);
      for (const rowValues of rows) {
        chunks.push(`${columnNames.map((_name, index) => {
          const text = cellText(rowValues[index] ?? null);
          return text === null ? nullText : tsvText(text);
        }).join("\t")}\n`);
      }
      break;
    case "json":
      chunks.push("[");
      rows.forEach((rowValues, rowIndex) => {
        chunks.push(`${rowIndex === 0 ? "\n  " : ",\n  "}${objectText(columnNames, rowValues)}`);
      });
      chunks.push(rows.length === 0 ? "]\n" : "\n]\n");
      break;
    case "jsonl":
      for (const rowValues of rows) chunks.push(`${objectText(columnNames, rowValues)}\n`);
      break;
    case "sql": {
      const prefix = `INSERT INTO ${qualifiedTable(options.tableName, options.dialect)} (${
        columnNames.map((name) => quoteIdentifier(name, options.dialect)).join(", ")}) VALUES (`;
      for (const rowValues of rows) {
        chunks.push(`${prefix}${columnNames.map((_name, index) => sqlLiteral(rowValues[index] ?? null, options.dialect)).join(", ")});\n`);
      }
      break;
    }
    case "markdown":
      chunks.push(`| ${columnNames.map(markdownText).join(" | ")} |\n| ${columnNames.map(() => "---").join(" | ")} |\n`);
      for (const rowValues of rows) {
        chunks.push(`| ${columnNames.map((_name, index) => markdownText(cellText(rowValues[index] ?? null) ?? "NULL")).join(" | ")} |\n`);
      }
      break;
  }
  return chunks;
}
