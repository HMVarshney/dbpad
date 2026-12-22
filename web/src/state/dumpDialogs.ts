import { signal } from "@preact/signals";
import type { CellValue } from "../types";
import type { ExportFormat } from "../components/exportFormats";
import type { ExportScope } from "./dumpOptions";

/** Which in-app dialog is open (one at a time per kind). Plain signals; the dialogs hold their own form state. */

export const restoreDialog = signal<{ profileId: string; database: string } | null>(null);
export const exportDumpDialog = signal<{ profileId: string; database: string; scope: ExportScope } | null>(null);
export const toolsDialog = signal<boolean>(false);
/** The "Running queries" panel of a connection. */
export const activityDialog = signal<{ profileId: string } | null>(null);

/** What an "Export data" dialog needs from the grid it was opened on. */
export interface ExportDataSource {
  tabId: string;
  profileId: string;
  database: string;
  kind: "postgres" | "clickhouse";
  /** The result's executed SQL (the "All rows" scope re-runs exactly this). */
  sql: string;
  columnNames: string[];
  /** Rows the grid holds (the "Loaded rows" scope serializes these). */
  rows: readonly (readonly CellValue[])[];
  /** Table tabs: `schema.table` for SQL INSERT; "" → `exported`. */
  tableName: string;
  /** Default file name without extension. */
  baseName: string;
  /** Whether the server may re-run the statement (read statements only). */
  allRowsAllowed: boolean;
  truncated: boolean;
  initialFormat?: ExportFormat;
}

export const exportDataDialog = signal<ExportDataSource | null>(null);
