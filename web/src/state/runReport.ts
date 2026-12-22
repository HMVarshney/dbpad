/** The report of a batch run: text, offsets and numbers only, never result rows (pure). */
import type { FailurePolicy, StatementStatus } from "./batchRun";

export interface ReportEntry {
  /** 1-based position in the batch. */
  number: number;
  status: StatementStatus;
  text: string;
  /** Offsets of the statement in the editor document when the batch started. */
  start: number;
  end: number;
  hasResultSet: boolean;
  rowsReturned: number;
  rowsAffected: number;
  durationMs: number | null;
  errorMessage: string;
  /** The result tab that was kept for it, if any (it may have been closed or trimmed since). */
  resultId: string | null;
}

export interface RunReport {
  batchId: string;
  entries: readonly ReportEntry[];
  finished: boolean;
  startedAtEpochMs: number;
  elapsedMs: number;
  /** Null: one at a time. */
  parallelLimit: number | null;
  onFailure: FailurePolicy;
  connectionName: string;
  database: string;
  stopReason: string | null;
  /** Why a parallel run was done one at a time. */
  fallbackNotice: string | null;
}

export interface ReportTotals {
  total: number;
  succeeded: number;
  failed: number;
  cancelled: number;
  notRun: number;
  running: number;
  queued: number;
  rowsReturned: number;
  rowsAffected: number;
}

export function reportTotals(entries: readonly ReportEntry[]): ReportTotals {
  const totals: ReportTotals = {
    total: entries.length, succeeded: 0, failed: 0, cancelled: 0, notRun: 0, running: 0, queued: 0,
    rowsReturned: 0, rowsAffected: 0,
  };
  for (const entry of entries) {
    totals[entry.status === "done" ? "succeeded" : entry.status] += 1;
    totals.rowsReturned += entry.rowsReturned;
    totals.rowsAffected += entry.rowsAffected;
  }
  return totals;
}

export function finishedCount(totals: ReportTotals): number {
  return totals.succeeded + totals.failed + totals.cancelled;
}

/** "118 succeeded, 2 failed": the outcomes that occurred. */
export function outcomeLine(totals: ReportTotals): string {
  const parts = [`${totals.succeeded} succeeded`];
  if (totals.failed > 0) parts.push(`${totals.failed} failed`);
  if (totals.cancelled > 0) parts.push(`${totals.cancelled} cancelled`);
  if (totals.notRun > 0) parts.push(`${totals.notRun} not run`);
  return parts.join(", ");
}

export function modeLabel(report: Pick<RunReport, "parallelLimit" | "onFailure">): string {
  const execution = report.parallelLimit === null ? "One at a time" : `Parallel ×${report.parallelLimit}`;
  return `${execution} · on failure: ${report.onFailure === "stop" ? "stop" : "skip and continue"}`;
}

export function firstLine(statementText: string): string {
  return statementText.trim().split("\n", 1)[0].trim();
}

/** Rows returned by a result set, else rows affected; null when the statement did not finish successfully. */
export function entryRows(entry: ReportEntry): number | null {
  if (entry.status !== "done") return null;
  return entry.hasResultSet ? entry.rowsReturned : entry.rowsAffected;
}

const STATUS_LABELS: Record<StatementStatus, string> = {
  queued: "queued", running: "running", done: "succeeded", failed: "failed", cancelled: "cancelled", notRun: "not run",
};

const toCell = (text: string) => text.replace(/[\t\r\n]+/g, " ");

/** The whole report as tab-separated text, one line per statement. */
export function reportText(entries: readonly ReportEntry[]): string {
  const lines = entries.map((entry) => [
    entry.number, STATUS_LABELS[entry.status], entryRows(entry) ?? "",
    entry.durationMs === null ? "" : Math.round(entry.durationMs), toCell(entry.errorMessage), toCell(firstLine(entry.text)),
  ].join("\t"));
  return ["#\tstatus\trows\tduration ms\terror\tstatement", ...lines].join("\n");
}

/** Each failed statement with its full error message. */
export function errorsText(entries: readonly ReportEntry[]): string {
  return entries.filter((entry) => entry.status === "failed")
    .map((entry) => `#${entry.number} ${entry.text}\n${entry.errorMessage}`)
    .join("\n\n");
}
