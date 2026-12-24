import { serializeRows, type ExportFormat } from "../components/exportFormats";
import type { ContextMenuItem } from "../components/explorer/ContextMenu";
import { writeClipboardText, type SelectionRectangle } from "../components/gridSelection";
import { exportDataDialog, type ExportDataSource } from "./dumpDialogs";
import { looksLikeReadStatement } from "./dumpOptions";
import { findProfile, type EditorTab, type ResultTab } from "./store";

/** What the Export data dialog needs from a tab's current result (undefined when there is no grid). */
export function exportSourceFor(editorTab: EditorTab, resultTab: ResultTab, initialFormat?: ExportFormat): ExportDataSource | undefined {
  const profile = findProfile(editorTab.profileId);
  const columns = resultTab.columns.value;
  if (!profile || profile.kind === "redis" || columns.length === 0) return undefined;
  const table = editorTab.kind === "table" ? editorTab.table : undefined;
  return {
    tabId: editorTab.id,
    profileId: editorTab.profileId,
    database: editorTab.database,
    kind: profile.kind === "clickhouse" ? "clickhouse" : "postgres",
    sql: resultTab.sql,
    columnNames: columns.map((column) => column.name),
    rows: resultTab.rows,
    tableName: table ? (table.schema ? `${table.schema}.${table.name}` : table.name) : "",
    baseName: table ? table.name : "result",
    allRowsAllowed: looksLikeReadStatement(resultTab.sql),
    truncated: resultTab.summary.value?.truncated === true,
    initialFormat,
  };
}

export function openExportData(editorTab: EditorTab, resultTab: ResultTab): void {
  const source = exportSourceFor(editorTab, resultTab);
  if (source) exportDataDialog.value = source;
}

const COPY_AS: { format: ExportFormat; label: string }[] = [
  { format: "csv", label: "Copy as CSV" },
  { format: "json", label: "Copy as JSON" },
  { format: "sql", label: "Copy as SQL INSERT" },
  { format: "markdown", label: "Copy as Markdown" },
];

/** Serializes the selected rectangle (with the same serializers as Export data) onto the clipboard. */
export function copySelectionAs(source: ExportDataSource, rectangle: SelectionRectangle, format: ExportFormat): Promise<void> {
  const lastColumn = Math.min(rectangle.lastColumn, source.columnNames.length - 1);
  const columnNames = source.columnNames.slice(rectangle.firstColumn, lastColumn + 1);
  const rows = source.rows.slice(rectangle.firstRow, rectangle.lastRow + 1).map((row) => row.slice(rectangle.firstColumn, lastColumn + 1));
  const text = serializeRows(columnNames, rows, { format, nullAsBackslashN: false, tableName: source.tableName, dialect: source.kind }).join("");
  return writeClipboardText(text);
}

/** The grid's context-menu items: Copy as …, Export data…. */
export function gridMenuItemsFor(editorTab: EditorTab, resultTab: ResultTab, rectangle: SelectionRectangle): ContextMenuItem[] {
  const source = exportSourceFor(editorTab, resultTab);
  if (!source) return [];
  return [
    ...COPY_AS.map((entry): ContextMenuItem => ({ label: entry.label, onSelect: () => { void copySelectionAs(source, rectangle, entry.format); } })),
    { label: "Export data…", separatorBefore: true, onSelect: () => { exportDataDialog.value = source; } },
  ];
}
