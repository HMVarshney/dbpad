import { carryGridScroll } from "./gridScroll";
import { cancelQuery, fetchStatements } from "../api";
import { buildWrappedQuery, type SqlDialect } from "../components/columnFilters";
import type { SortKey } from "../components/sqlWrap";
import { buildTableQuery, tableBaseSql } from "../components/tableQuery";
import { statementKey, type TableSpec } from "./tabModel";
import { runBatch } from "./batchRunner";
import { kindOf, loadEditTarget, streamIntoResult, tabTarget, TRANSACTION_END_PATTERN, trimOldResults } from "./resultStream";
import { loadForeignKeysForResult } from "./foreignKeys";
import { highlightRange } from "../components/editorHighlight";
import type { Statement } from "../types";
import { confirmDiscardPending } from "./edits";
import { confirmDialog } from "./dialogs";
import { confirmHeavyReads } from "./heavyRead";
import { classifyStatement } from "./statementKind";
import { buildWritePreview } from "./writePreview";
import { buildExplainSql, type ExplainMode } from "./explainModel";
import { editorViewFor } from "./editorRegistry";
import {
  createResultTab, editorTabs, findProfile, historyVersion, rowCap, runtimeFor, setRowCap, updateTableSpec,
  type EditorTab, type ResultTab, type ResultTabSeed, type TabRuntime,
} from "./store";

/** SQL dialect used to build wrapped re-queries and column filter terms. */
export function dialectOf(editorTab: EditorTab): SqlDialect {
  return kindOf(editorTab) === "clickhouse" ? "clickhouse" : "postgres";
}

interface RunOptions {
  rowCapOverride?: number;
  /** Swaps one existing result tab in place; the new tab inherits its pin, widths, original SQL, sort and filter. */
  replaceResultId?: string;
  /** With `replaceResultId`: the sort and WHERE text to apply (the executed SQL is then the wrapped statement). */
  sortAndFilter?: { sort: readonly SortKey[]; filter: string };
  /** Table tabs: the generated query's provenance (replaces what a replaced tab would pass on, except widths). */
  tableSeed?: ResultTabSeed;
  /** The caller already asked the user about the pending edits it is about to throw away. */
  discardConfirmed?: boolean;
}

/** A re-query gives a result a new id; the batch report's "Result" button has to follow it. */
function moveReportResult(tabRuntime: TabRuntime, replacedResultId: string, newResultId: string): void {
  const report = tabRuntime.runReport.peek();
  if (!report?.entries.some((entry) => entry.resultId === replacedResultId)) return;
  tabRuntime.runReport.value = {
    ...report,
    entries: report.entries.map((entry) => (entry.resultId === replacedResultId ? { ...entry, resultId: newResultId } : entry)),
  };
}

/**
 * ClickHouse has no transaction to roll back, so statements that change data are shown and confirmed first.
 * A read-only connection is not asked: the server side refuses the statement anyway.
 */
async function confirmClickHouseWrites(editorTab: EditorTab, statementTexts: readonly string[]): Promise<boolean> {
  const profile = findProfile(editorTab.profileId);
  if (profile?.kind !== "clickhouse" || profile.readOnly) return true;
  const changingStatements = statementTexts
    .map((statementText, statementIndex) => ({ number: statementIndex + 1, text: statementText }))
    .filter((statement) => classifyStatement(statement.text, "clickhouse").changesData);
  if (changingStatements.length === 0) return true;
  const database = editorTab.database;
  const confirmed = await confirmDialog({
    title: "Run this statement?",
    message: `It changes data or tables on ${profile.name}${profile.prod ? ", a production connection" : ""}. ClickHouse cannot roll it back.`,
    sqlPreview: buildWritePreview(changingStatements),
    confirmLabel: "Run statement",
    destructive: true,
  });
  // the tab may have been closed or switched to another database while the dialog was open
  return confirmed && editorTabs.peek().includes(editorTab) && editorTab.database === database;
}

/**
 * Runs statements sequentially, each into a result tab; stops at the first failure (several statements from the
 * editor go through `runBatch` instead). A statement whose text matches an
 * existing result tab (`statementKey`) overwrites that tab in place; any other statement gets a new tab, and earlier
 * results stay until closed or trimmed.
 */
async function runStatements(editorTab: EditorTab, statementTexts: string[], options: RunOptions = {}): Promise<void> {
  const { rowCapOverride, replaceResultId, sortAndFilter, tableSeed, discardConfirmed } = options;
  const tabRuntime = runtimeFor(editorTab.id);
  if (tabRuntime.runningQueryId.value) return;

  // a table tab's generated query is always a read
  if (!tableSeed && !(await confirmClickHouseWrites(editorTab, statementTexts))) return;
  if (!(await confirmHeavyReads(editorTab, statementTexts))) return;

  // Results made during this call are never matched again (two identical statements of one Run all keep both results).
  const createdThisRun = new Set<string>();
  const sameStatementResult = (statementText: string): ResultTab | undefined => {
    if (replaceResultId !== undefined || tableSeed) return undefined;
    return tabRuntime.resultTabs.value.find((resultTab) => !createdThisRun.has(resultTab.id)
      && resultTab.state.peek() !== "running" && statementKey(resultTab.originalSql) === statementKey(statementText));
  };
  const resultTabsAboutToBeReplaced = replaceResultId !== undefined
    ? tabRuntime.resultTabs.value.filter((resultTab) => resultTab.id === replaceResultId)
    : [...new Set(statementTexts.flatMap((statementText) => sameStatementResult(statementText) ?? []))];
  if (!discardConfirmed && !(await confirmDiscardPending(resultTabsAboutToBeReplaced))) return;
  // the awaited dialog may have let something else start on this tab
  if (tabRuntime.runningQueryId.value) return;
  tabRuntime.stopRequested = false;

  for (const statementText of statementTexts) {
    if (tabRuntime.stopRequested) break;
    const rerunTab = sameStatementResult(statementText);
    const replacedId = replaceResultId ?? rerunTab?.id;
    const replacedIndex = tabRuntime.resultTabs.value.findIndex((existing) => existing.id === replacedId);
    const replacedTab = replacedIndex >= 0 ? tabRuntime.resultTabs.value[replacedIndex] : undefined;
    const resultTab = createResultTab(statementText, rowCapOverride ?? rowCap.value, tableSeed
      ? { ...tableSeed, columnWidths: replacedTab?.columnWidths.peek() }
      // running the same text again starts fresh (no old sort/filter), keeping only the column widths and the pin
      : rerunTab ? { columnWidths: rerunTab.columnWidths.peek() }
      : replacedTab && {
        originalSql: replacedTab.originalSql,
        sort: sortAndFilter?.sort ?? replacedTab.sort,
        filter: sortAndFilter?.filter ?? replacedTab.filter,
        columnWidths: replacedTab.columnWidths.peek(),
      });
    if (replacedTab) {
      carryGridScroll(replacedTab.id, resultTab.id);
      resultTab.previous = replacedTab.state.peek() === "running" ? replacedTab.previous : replacedTab;
    }
    if (replacedTab) {
      resultTab.pinned.value = replacedTab.pinned.peek();
      resultTab.customTitle.value = replacedTab.customTitle.peek();
      moveReportResult(tabRuntime, replacedTab.id, resultTab.id);
    }
    tabRuntime.resultTabs.value = replacedIndex >= 0
      ? tabRuntime.resultTabs.value.map((existing, index) => (index === replacedIndex ? resultTab : existing))
      : [...tabRuntime.resultTabs.value, resultTab];
    tabRuntime.activeResultId.value = resultTab.id;
    createdThisRun.add(resultTab.id);
    trimOldResults(tabRuntime, resultTab.id);

    const queryId = crypto.randomUUID();
    tabRuntime.runningQueryId.value = queryId;
    const succeeded = await streamIntoResult(editorTab, tabRuntime, resultTab, queryId, tabTarget(editorTab));
    // describe runs on the tab's session, so it must finish before the tab counts as idle (or the next statement starts)
    if (succeeded) {
      await loadEditTarget(editorTab, resultTab, tabTarget(editorTab));
      loadForeignKeysForResult(editorTab, resultTab);
      if (TRANSACTION_END_PATTERN.test(statementText)) tabRuntime.transactionNotice.value = false;
    }
    tabRuntime.runningQueryId.value = null;
    historyVersion.value += 1;
    if (!succeeded) break;
  }
}

function showError(editorTab: EditorTab, message: string): void {
  const tabRuntime = runtimeFor(editorTab.id);
  const failedResult = createResultTab("", 0);
  failedResult.error.value = { message, cancelled: false, sessionReset: false, readOnlyBlocked: false };
  failedResult.state.value = "error";
  tabRuntime.resultTabs.value = [...tabRuntime.resultTabs.value, failedResult];
  tabRuntime.activeResultId.value = failedResult.id;
  trimOldResults(tabRuntime, failedResult.id);
}

/** The selection, else the statement under the cursor (highlighted like a run); undefined when there is none. */
async function statementAtCursor(editorTab: EditorTab): Promise<string | undefined> {
  const editorView = editorViewFor(editorTab.id);
  if (!editorView || runtimeFor(editorTab.id).runningQueryId.value) return undefined;
  const selectionRange = editorView.state.selection.main;
  if (!selectionRange.empty) {
    const selectedText = editorView.state.sliceDoc(selectionRange.from, selectionRange.to);
    if (selectedText.trim()) {
      highlightRange(editorView, selectionRange.from, selectionRange.to);
      return selectedText;
    }
  }
  const statementsResponse = await fetchStatements(editorView.state.doc.toString(), kindOf(editorTab), selectionRange.head);
  const currentStatement = statementsResponse.current;
  if (!currentStatement || !currentStatement.text.trim()) return undefined;
  highlightRange(editorView, currentStatement.start, currentStatement.end);
  return currentStatement.text;
}

/**
 * A non-empty selection runs as it is, unless it holds several statements: then it is a batch. Returns false when
 * there is no selection (the caller runs the statement under the cursor).
 */
async function runSelection(editorTab: EditorTab): Promise<boolean> {
  const editorView = editorViewFor(editorTab.id);
  if (!editorView || runtimeFor(editorTab.id).runningQueryId.value) return false;
  const { from, to } = editorView.state.selection.main;
  const selectedText = editorView.state.sliceDoc(from, to);
  if (!selectedText.trim()) return false;
  const statementsResponse = await fetchStatements(selectedText, kindOf(editorTab));
  const selectedStatements = statementsResponse.statements.filter((statement: Statement) => statement.text.trim());
  highlightRange(editorView, from, to);
  if (selectedStatements.length > 1) {
    await runBatch(editorTab, selectedStatements.map((statement) => ({
      text: statement.text, start: statement.start + from, end: statement.end + from,
    })));
  } else {
    await runStatements(editorTab, [selectedText]);
  }
  return true;
}

export async function runAtCursor(editorTab: EditorTab): Promise<void> {
  try {
    if (await runSelection(editorTab)) return;
    const statementText = await statementAtCursor(editorTab);
    if (statementText !== undefined) await runStatements(editorTab, [statementText]);
  } catch (requestError) {
    showError(editorTab, requestError instanceof Error ? requestError.message : String(requestError));
  }
}

/**
 * EXPLAINs the selection / statement under the cursor and shows the plan in the results. "plan" never runs the
 * statement; "analyze" (Postgres) really executes it, so it is limited to plain reads (`buildExplainSql`) and a
 * prod connection asks first.
 */
export async function explainAtCursor(editorTab: EditorTab, mode: ExplainMode): Promise<void> {
  try {
    const statementText = await statementAtCursor(editorTab);
    if (statementText === undefined) return;
    const explainBuild = buildExplainSql(statementText, dialectOf(editorTab), mode);
    if ("problem" in explainBuild) {
      showError(editorTab, explainBuild.problem);
      return;
    }
    if (mode === "analyze" && findProfile(editorTab.profileId)?.prod) {
      const confirmed = await confirmDialog({
        title: "Explain analyze on production?",
        message: "EXPLAIN ANALYZE runs the statement for real (a slow query stays slow, and a function with side effects fires). "
          + "Use Explain to see the plan without running it.",
        confirmLabel: "Run explain analyze",
        destructive: true,
      });
      if (!confirmed) return;
    }
    await runStatements(editorTab, [explainBuild.sql]);
  } catch (requestError) {
    showError(editorTab, requestError instanceof Error ? requestError.message : String(requestError));
  }
}

/** Runs `sqlText` on the tab without needing its editor view (used right after a tab was created from the explorer). */
export function runSql(editorTab: EditorTab, sqlText: string): Promise<void> {
  return runStatements(editorTab, [sqlText]);
}

export async function runAll(editorTab: EditorTab): Promise<void> {
  const editorView = editorViewFor(editorTab.id);
  if (!editorView || runtimeFor(editorTab.id).runningQueryId.value) return;
  try {
    const statementsResponse = await fetchStatements(editorView.state.doc.toString(), kindOf(editorTab));
    const runnableStatements = statementsResponse.statements.filter((statement: Statement) => statement.text.trim());
    if (runnableStatements.length === 0) return;
    if (runnableStatements.length === 1) await runStatements(editorTab, [runnableStatements[0].text]);
    else await runBatch(editorTab, runnableStatements);
  } catch (requestError) {
    showError(editorTab, requestError instanceof Error ? requestError.message : String(requestError));
  }
}

export function fetchMoreRows(editorTab: EditorTab, resultTab: ResultTab): Promise<void> {
  return runStatements(editorTab, [resultTab.sql], { rowCapOverride: resultTab.rowCap * 10, replaceResultId: resultTab.id });
}

/** Re-runs the result tab's executed statement (current sort/filter wrapping, same row cap) in place. */
export function rerunResult(editorTab: EditorTab, resultTab: ResultTab): Promise<void> {
  return runStatements(editorTab, [resultTab.sql], { rowCapOverride: resultTab.rowCap, replaceResultId: resultTab.id });
}

/** Statements a row-cap change may re-run by itself: reads only, never DML or DDL. */
const READ_STATEMENT_PATTERN = /^\s*(select|show|values|table|describe|desc|exists)\b/i;

/**
 * Sets the row cap and reloads the tab's current result with it (table tabs always; consoles only when the
 * result came from a plain read, so changing the cap never re-executes an UPDATE or INSERT … RETURNING).
 */
export async function changeRowCap(editorTab: EditorTab, newRowCap: number): Promise<void> {
  setRowCap(newRowCap);
  const tabRuntime = runtimeFor(editorTab.id);
  if (tabRuntime.runningQueryId.value) return;
  if (editorTab.kind === "table") {
    if (tabRuntime.resultTabs.value.length > 0) await runTableTab(editorTab);
    return;
  }
  const activeResult = tabRuntime.resultTabs.value.find((resultTab) => resultTab.id === tabRuntime.activeResultId.value);
  if (!activeResult || activeResult.rowCap === newRowCap || activeResult.state.peek() === "running") return;
  if (!activeResult.summary.peek()?.hasResultSet || !READ_STATEMENT_PATTERN.test(activeResult.originalSql)) return;
  await runStatements(editorTab, [activeResult.sql], { rowCapOverride: newRowCap, replaceResultId: activeResult.id });
}

/**
 * Re-runs the result tab's original statement wrapped with the given sort and WHERE text, replacing the tab.
 * A table tab keeps its sort as ORDER BY text, so only the WHERE text goes through here for it.
 */
export function applySortAndFilter(
  editorTab: EditorTab, resultTab: ResultTab, sort: readonly SortKey[], filter: string,
): Promise<void> {
  if (editorTab.kind === "table") return runTableTab(editorTab, { where: filter });
  return runStatements(editorTab, [buildWrappedQuery(resultTab.originalSql, sort, filter)], {
    rowCapOverride: resultTab.rowCap,
    replaceResultId: resultTab.id,
    sortAndFilter: { sort, filter },
  });
}

/**
 * Runs a table tab's generated query (`SELECT * FROM <table> [WHERE …] [ORDER BY …]`), optionally after changing
 * its WHERE / ORDER BY; the result replaces the tab's current one. Changes are only applied
 * once the user has agreed to discard pending edits.
 */
export async function runTableTab(
  editorTab: EditorTab, changes: Partial<Pick<TableSpec, "where" | "orderBy">> = {},
): Promise<void> {
  const tabRuntime = runtimeFor(editorTab.id);
  if (!editorTab.table || tabRuntime.runningQueryId.value) return;
  const currentResult = tabRuntime.resultTabs.value[0];
  if (currentResult && !(await confirmDiscardPending([currentResult]))) return;
  if (tabRuntime.runningQueryId.value) return;
  updateTableSpec(editorTab.id, changes);
  const spec = editorTab.table;
  const dialect = dialectOf(editorTab);
  await runStatements(editorTab, [buildTableQuery(spec, dialect)], {
    // Refresh / Load use the toolbar's row cap; a changed WHERE or ORDER BY keeps the result's (fetched-more) cap
    rowCapOverride: Object.keys(changes).length === 0 ? undefined : currentResult?.rowCap,
    replaceResultId: currentResult?.id,
    discardConfirmed: true,
    tableSeed: { originalSql: tableBaseSql(spec.schema, spec.name, dialect), sort: [], filter: spec.where.trim() },
  });
}

export async function cancelRunning(editorTab: EditorTab): Promise<void> {
  const tabRuntime = runtimeFor(editorTab.id);
  if (tabRuntime.activeBatch) {
    tabRuntime.activeBatch.cancel();
    return;
  }
  const queryId = tabRuntime.runningQueryId.value;
  if (!queryId) return;
  tabRuntime.stopRequested = true;
  try {
    await cancelQuery(queryId);
  } catch {
    /* the stream will report the outcome */
  }
}
