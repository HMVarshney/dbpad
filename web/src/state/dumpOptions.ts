import type { DumpFormat, ExportDumpRequest, Kind } from "../types";

/** Pure logic of the restore / pg_dump dialogs (defaults, validation, summaries); the dialogs only render it. */

export interface RestoreOptions {
  singleTransaction: boolean;
  stopOnError: boolean;
  noOwner: boolean;
  noPrivileges: boolean;
  /** Destructive (--clean --if-exists); pg_restore formats only. */
  clean: boolean;
  jobs: number;
}

export const DEFAULT_RESTORE_OPTIONS: RestoreOptions = {
  singleTransaction: true, stopOnError: true, noOwner: true, noPrivileges: true, clean: false, jobs: 1,
};

export const FORMAT_LABELS: Record<DumpFormat, string> = {
  plain: "Plain SQL (psql)", custom: "Custom archive (pg_restore)", tar: "Tar archive (pg_restore)", directory: "Directory archive (pg_restore)",
};

export function usesPgRestore(format: DumpFormat): boolean {
  return format !== "plain";
}

/** Parallel jobs exist for custom and directory archives only. */
export function supportsJobs(format: DumpFormat): boolean {
  return format === "custom" || format === "directory";
}

export interface RestoreTargetProfile { kind: Kind; readOnly: boolean; prod: boolean }

/** Why the restore cannot start at all (before any typed confirmation), or null. */
export function restoreBlockReason(
  profile: RestoreTargetProfile, filePath: string, database: string,
): string | null {
  if (profile.kind !== "postgres") return "Dump restore is available for Postgres connections only.";
  if (profile.readOnly) return "This connection is read-only. Turn read-only off in the connection settings to restore a dump.";
  if (!filePath) return "Choose a dump file.";
  if (!database) return "Choose the target database.";
  return null;
}

/** Prod connections need the database name typed exactly. */
export function confirmationSatisfied(profile: { prod: boolean }, database: string, typedName: string): boolean {
  return !profile.prod || typedName === database;
}

/** Options the chosen format cannot use are dropped. */
export function normalizeRestoreOptions(format: DumpFormat, options: RestoreOptions): RestoreOptions {
  const normalized = { ...options };
  if (!usesPgRestore(format)) {
    normalized.clean = false;
    normalized.noOwner = false;
    normalized.noPrivileges = false;
  }
  if (!supportsJobs(format) || normalized.singleTransaction) normalized.jobs = 1;
  return normalized;
}

/** Notes shown under the options (not blocking). */
export function restoreOptionNotes(format: DumpFormat, options: RestoreOptions): string[] {
  const notes: string[] = [];
  if (options.singleTransaction && !options.stopOnError) {
    notes.push("A single transaction cannot continue after an error, so stop-on-error is applied.");
  }
  if (options.singleTransaction) {
    notes.push("Single transaction: if the restore fails or is cancelled, nothing is restored (it is rolled back).");
  } else {
    notes.push("Without a single transaction, a failed or cancelled restore leaves the part that already ran.");
  }
  if (options.clean) notes.push("Clean drops existing objects of the dump before recreating them.");
  if (usesPgRestore(format) && options.jobs > 1) notes.push("Parallel jobs show no byte progress.");
  return notes;
}

export function formatBytes(byteCount: number): string {
  if (byteCount < 1024) return `${byteCount} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let value = byteCount / 1024;
  let unitIndex = 0;
  while (value >= 1024 && unitIndex < units.length - 1) { value /= 1024; unitIndex += 1; }
  return `${value >= 100 ? value.toFixed(0) : value.toFixed(1)} ${units[unitIndex]}`;
}

export interface SummaryLine { label: string; value: string }

export function restoreSummary(input: {
  filePath: string; sizeBytes: number; format: DumpFormat; connectionName: string; database: string; options: RestoreOptions;
}): SummaryLine[] {
  const { options } = input;
  const optionNames = [
    options.singleTransaction ? "single transaction" : "",
    options.stopOnError || options.singleTransaction ? "stop on first error" : "continue after errors",
    options.noOwner ? "no owner" : "", options.noPrivileges ? "no privileges" : "",
    options.clean ? "CLEAN (drops existing objects)" : "", options.jobs > 1 ? `${options.jobs} jobs` : "",
  ].filter((name) => name !== "");
  return [
    { label: "File", value: input.filePath },
    { label: "Size", value: formatBytes(input.sizeBytes) },
    { label: "Format", value: FORMAT_LABELS[input.format] },
    { label: "Target", value: `${input.connectionName} · ${input.database}` },
    { label: "Options", value: optionNames.join(", ") },
  ];
}

// ---------- pg_dump export ----------

export type ExportScope =
  | { kind: "database" }
  | { kind: "schema"; schema: string }
  | { kind: "tables"; tables: { schema: string; name: string }[] };

export interface ExportDumpOptions {
  content: "all" | "schema" | "data";
  format: "plain" | "custom";
  noOwner: boolean;
  noPrivileges: boolean;
  inserts: boolean;
  clean: boolean;
}

export const DEFAULT_EXPORT_OPTIONS: ExportDumpOptions = {
  content: "all", format: "plain", noOwner: true, noPrivileges: true, inserts: false, clean: false,
};

export function defaultDumpFileName(database: string, format: "plain" | "custom"): string {
  return `${database}_dump.${format === "plain" ? "sql" : "dump"}`;
}

/** "schema.table" per line (or comma separated); a bare name means schema `public`. */
export function parseTableList(text: string): { schema: string; name: string }[] {
  return text.split(/[\n,]/).map((entry) => entry.trim()).filter((entry) => entry !== "").map((entry) => {
    const dotIndex = entry.indexOf(".");
    return dotIndex < 0 ? { schema: "public", name: entry } : { schema: entry.slice(0, dotIndex), name: entry.slice(dotIndex + 1) };
  });
}

export function exportScopeProblem(scope: ExportScope): string | null {
  if (scope.kind === "schema" && scope.schema.trim() === "") return "Enter a schema name.";
  if (scope.kind === "tables" && scope.tables.length === 0) return "Enter at least one table (schema.table).";
  return null;
}

export function buildExportRequest(input: {
  profileId: string; database: string; scope: ExportScope; options: ExportDumpOptions; outputPath: string;
}): ExportDumpRequest {
  return {
    profileId: input.profileId, database: input.database,
    schemas: input.scope.kind === "schema" ? [input.scope.schema.trim()] : [],
    tables: input.scope.kind === "tables" ? input.scope.tables : [],
    ...input.options, outputPath: input.outputPath,
  };
}

export function exportSummary(input: {
  connectionName: string; database: string; scope: ExportScope; options: ExportDumpOptions; outputPath: string;
}): SummaryLine[] {
  const scopeText = input.scope.kind === "database" ? "whole database"
    : input.scope.kind === "schema" ? `schema ${input.scope.schema}`
      : `tables ${input.scope.tables.map((table) => `${table.schema}.${table.name}`).join(", ")}`;
  const { options } = input;
  const optionNames = [
    options.content === "all" ? "schema + data" : options.content === "schema" ? "schema only" : "data only",
    options.format === "plain" ? "plain SQL" : "custom archive",
    options.noOwner ? "no owner" : "", options.noPrivileges ? "no privileges" : "",
    options.inserts ? "INSERT statements" : "", options.clean ? "clean + if exists" : "",
  ].filter((name) => name !== "");
  return [
    { label: "Source", value: `${input.connectionName} · ${input.database}` },
    { label: "Scope", value: scopeText },
    { label: "Options", value: optionNames.join(", ") },
    { label: "File", value: input.outputPath },
  ];
}

// ---------- job progress ----------

export function progressPercent(bytesDone: number, bytesTotal: number): number | null {
  if (bytesTotal <= 0) return null;
  return Math.min(100, Math.floor((bytesDone / bytesTotal) * 100));
}

// ---------- export data ----------

/** Statements the server may re-run for "All rows" (it checks again; this only decides whether the option is offered). */
export function looksLikeReadStatement(sql: string): boolean {
  const withoutComments = sql.replace(/\/\*[\s\S]*?\*\//g, " ").replace(/--[^\n]*/g, " ").trim();
  const firstWord = withoutComments.match(/^[a-z]+/i)?.[0].toUpperCase() ?? "";
  if (["SELECT", "VALUES", "TABLE", "SHOW", "DESCRIBE", "DESC", "EXISTS"].includes(firstWord)) return !/\binto\b/i.test(withoutComments);
  if (firstWord === "WITH") return !/\b(insert|update|delete|merge|into)\b/i.test(withoutComments);
  return false;
}
