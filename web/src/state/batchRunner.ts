/**
 * Runs a batch of statements (Run all, or a selection of several): one at a time on the tab's session, or in parallel
 * on worker sessions. The scheduling rules are in batchRun.ts; this is what talks to the server and the tab.
 */
import { cancelQuery, closeSession } from "../api";
import type { Statement } from "../types";
import { createSlotLimiter, startBatch, type AcquireSlot, type StatementOutcome } from "./batchRun";
import { confirmDialog } from "./dialogs";
import { confirmHeavyReads } from "./heavyRead";
import { confirmDiscardPending, countPendingChanges } from "./edits";
import { loadForeignKeysForResult } from "./foreignKeys";
import { carryGridScroll } from "./gridScroll";
import { kindOf, loadEditTarget, streamIntoResult, TRANSACTION_END_PATTERN, trimOldResults, type RunTarget } from "./resultStream";
import { reportTotals, type ReportEntry, type RunReport } from "./runReport";
import { MAX_PARALLEL_LIMIT, runSettings } from "./runSettings";
import { classifyStatement, type StatementKind } from "./statementKind";
import { buildWritePreview } from "./writePreview";
import {
  createResultTab, editorTabs, findProfile, historyVersion, rowCap, RUN_REPORT_VIEW, runtimeFor, tabRemovedListeners,
  type EditorTab, type ResultTab,
} from "./store";
import { MAX_KEPT_RESULT_TABS, statementKey } from "./tabModel";

const REPORT_FLUSH_INTERVAL_MS = 100;
const ELAPSED_REFRESH_MS = 500;
const HISTORY_BUMP_INTERVAL_MS = 1000;
/** A cancel sent before the server registered the query is lost, so it is sent again while the statement runs. */
const CANCEL_RESEND_INTERVAL_MS = 1000;

/** At most this many parallel statements per connection, across all tabs. */
const profileSlots = new Map<string, AcquireSlot>();

function slotLimiterFor(profileId: string): AcquireSlot {
  let limiter = profileSlots.get(profileId);
  if (!limiter) {
    limiter = createSlotLimiter(MAX_PARALLEL_LIMIT);
    profileSlots.set(profileId, limiter);
  }
  return limiter;
}

/** Why a parallel run has to go one at a time on the tab's session; null when it can run in parallel. */
function sequentialReason(inTransaction: boolean, statementKinds: readonly StatementKind[]): string | null {
  if (inTransaction) return "this tab has an open transaction";
  const statementIndex = statementKinds.findIndex((statementKind) => statementKind.sessionKeyword !== null);
  if (statementIndex < 0) return null;
  return `statement #${statementIndex + 1} is ${statementKinds[statementIndex].sessionKeyword}, which depends on the tab's session`;
}

export async function runBatch(editorTab: EditorTab, statements: readonly Statement[]): Promise<void> {
  const tabRuntime = runtimeFor(editorTab.id);
  const profile = findProfile(editorTab.profileId);
  if (tabRuntime.runningQueryId.value || !profile) return;
  const settings = runSettings.peek();
  const profileId = editorTab.profileId;
  const database = editorTab.database;
  const kind = kindOf(editorTab);
  const statementKinds = statements.map((statement) => classifyStatement(statement.text, kind));
  const wantsParallel = settings.execution === "parallel";
  const askedInParallel = wantsParallel && sequentialReason(tabRuntime.inTransaction.peek(), statementKinds) === null;
  // an awaited dialog may have let the tab be closed, switched to another database, or start something else
  const isStillReady = () => editorTabs.peek().includes(editorTab) && editorTab.database === database
    && tabRuntime.runningQueryId.peek() === null;

  const changingStatements = statements
    .map((statement, statementIndex) => ({ number: statementIndex + 1, text: statement.text }))
    .filter((_statement, statementIndex) => statementKinds[statementIndex].changesData);
  const changingCount = changingStatements.length;
  // ClickHouse has no transaction to roll back, so its writes are always confirmed (read-only: refused anyway)
  const warnsNoRollback = kind === "clickhouse" && !profile.readOnly;
  const warnsProduction = profile.prod && !profile.readOnly;
  if (changingCount > 0 && (askedInParallel || warnsProduction || warnsNoRollback)) {
    const sentences = [`${changingCount} of ${statements.length} statements change data.`];
    if (askedInParallel) sentences.push("They run in parallel, so the order in which they finish is not guaranteed.");
    if (warnsProduction) sentences.push(`${profile.name} is a production connection.`);
    if (warnsNoRollback) sentences.push("ClickHouse cannot roll them back.");
    const confirmed = await confirmDialog({
      title: `Run ${statements.length} statements?`,
      message: sentences.join(" "),
      sqlPreview: buildWritePreview(changingStatements),
      confirmLabel: "Run statements",
      destructive: true,
    });
    if (!confirmed || !isStillReady()) return;
  }

  if (!(await confirmHeavyReads(editorTab, statements.map((statement) => statement.text))) || !isStillReady()) return;

  // results that existed before this batch may be overwritten by a statement with the same text
  const olderResults = tabRuntime.resultTabs.peek().filter((resultTab) => resultTab.state.peek() !== "running");
  const statementKeys = new Set(statements.map((statement) => statementKey(statement.text)));
  const replaceable = olderResults.filter((resultTab) => statementKeys.has(statementKey(resultTab.originalSql)));
  const confirmedPendingCounts = new Map(replaceable.map((resultTab) => [resultTab.id, countPendingChanges([resultTab])]));
  if (!(await confirmDiscardPending(replaceable)) || !isStillReady()) return;

  const fallbackReason = wantsParallel ? sequentialReason(tabRuntime.inTransaction.peek(), statementKinds) : null;
  // never more parallel than what was confirmed
  const parallelLimit = askedInParallel && fallbackReason === null ? settings.parallelLimit : null;

  const batchId = crypto.randomUUID();
  const batchRowCap = rowCap.peek();
  const startedAt = performance.now();
  const entries: ReportEntry[] = statements.map((statement, statementIndex) => ({
    number: statementIndex + 1, status: "queued", text: statement.text, start: statement.start, end: statement.end,
    hasResultSet: false, rowsReturned: 0, rowsAffected: 0, durationMs: null, errorMessage: "", resultId: null,
  }));
  const reportBase = {
    batchId, startedAtEpochMs: Date.now(), parallelLimit, onFailure: settings.onFailure,
    connectionName: profile.name, database: database || profile.database,
    fallbackNotice: fallbackReason === null ? null : `Ran one at a time: ${fallbackReason}.`,
  };
  let reportChanged = false;
  let lastFlushAt = 0;
  let lastHistoryBumpAt = startedAt;
  let historyIsStale = false;
  const flushReport = (finished: boolean, stopReason: string | null) => {
    reportChanged = false;
    lastFlushAt = performance.now();
    tabRuntime.runReport.value = {
      ...reportBase, entries: entries.map((entry) => ({ ...entry })), finished, stopReason, elapsedMs: lastFlushAt - startedAt,
    } satisfies RunReport;
  };

  tabRuntime.runningQueryId.value = batchId;
  tabRuntime.stopRequested = false;
  tabRuntime.userPickedView = false;
  tabRuntime.runReportHidden.value = false;
  tabRuntime.runReportAttention.value = false;
  flushReport(false, null);
  const showsReportFromStart = statements.length > MAX_KEPT_RESULT_TABS;
  if (showsReportFromStart) tabRuntime.activeResultId.value = RUN_REPORT_VIEW;

  const claimedResultIds = new Set<string>();
  const statementIndexOfResult = new Map<string, number>();
  const usedWorkerSessions = new Set<string>();
  const inFlightQueryIds = new Set<string>();
  let activatedStatementIndex = -1;
  let stoppedFromOutside = false;

  const activate = (resultTab: ResultTab, statementIndex: number) => {
    if (showsReportFromStart || tabRuntime.userPickedView || statementIndex < activatedStatementIndex) return;
    activatedStatementIndex = statementIndex;
    tabRuntime.activeResultId.value = resultTab.id;
  };

  /** Synchronous: two identical statements running at once must not both take the same old result. */
  const claimReplaced = (statementText: string): ResultTab | undefined => {
    const replaced = tabRuntime.resultTabs.peek().find((resultTab) => confirmedPendingCounts.has(resultTab.id)
      && !claimedResultIds.has(resultTab.id) && resultTab.state.peek() !== "running"
      && statementKey(resultTab.originalSql) === statementKey(statementText)
      // edits made since the batch was confirmed are never thrown away
      && countPendingChanges([resultTab]) <= (confirmedPendingCounts.get(resultTab.id) ?? 0));
    if (replaced) claimedResultIds.add(replaced.id);
    return replaced;
  };

  const executeStatement = async (statement: Statement, workerIndex: number, statementIndex: number): Promise<StatementOutcome> => {
    const sessionId = parallelLimit === null ? editorTab.id : `${editorTab.id}:batch:${workerIndex}`;
    const target: RunTarget = { sessionId, profileId, database };
    if (parallelLimit !== null) usedWorkerSessions.add(sessionId);
    const statementStartedAt = performance.now();
    const replacedTab = claimReplaced(statement.text);
    const resultTab = createResultTab(statement.text, batchRowCap, replacedTab && { columnWidths: replacedTab.columnWidths.peek() });
    statementIndexOfResult.set(resultTab.id, statementIndex);
    let isAttached = false;
    // a new result joins the strip only once it turns out to be a result set, in statement order
    const attach = () => {
      if (isAttached) return;
      isAttached = true;
      const resultTabs = tabRuntime.resultTabs.peek();
      const laterPosition = resultTabs.findIndex((existing) => (statementIndexOfResult.get(existing.id) ?? -1) > statementIndex);
      const position = laterPosition < 0 ? resultTabs.length : laterPosition;
      tabRuntime.resultTabs.value = [...resultTabs.slice(0, position), resultTab, ...resultTabs.slice(position)];
      activate(resultTab, statementIndex);
      trimOldResults(tabRuntime, resultTab.id);
    };
    if (replacedTab) {
      carryGridScroll(replacedTab.id, resultTab.id);
      resultTab.previous = replacedTab;
      resultTab.pinned.value = replacedTab.pinned.peek();
      resultTab.customTitle.value = replacedTab.customTitle.peek();
      isAttached = true;
      tabRuntime.resultTabs.value = tabRuntime.resultTabs.peek().map((existing) => (existing.id === replacedTab.id ? resultTab : existing));
      activate(resultTab, statementIndex);
    }

    const queryId = crypto.randomUUID();
    inFlightQueryIds.add(queryId);
    let succeeded: boolean;
    try {
      succeeded = await streamIntoResult(editorTab, tabRuntime, resultTab, queryId, target, attach);
    } finally {
      inFlightQueryIds.delete(queryId);
    }
    const summary = resultTab.summary.peek();
    const errorEvent = resultTab.error.peek();
    const hasResultSet = succeeded && summary?.hasResultSet === true;
    if (hasResultSet) attach();
    // describe runs on the same session, so it must finish before the lane takes its next statement
    if (hasResultSet && !stoppedFromOutside) {
      await loadEditTarget(editorTab, resultTab, target);
      loadForeignKeysForResult({ ...editorTab, profileId, database }, resultTab);
    }
    if (succeeded && parallelLimit === null && TRANSACTION_END_PATTERN.test(statement.text)) {
      tabRuntime.transactionNotice.value = false;
    }

    // failures and statements without a result set live in the report only (a pinned tab stays)
    const isKept = isAttached && (hasResultSet || resultTab.pinned.peek());
    if (isAttached && !isKept) {
      tabRuntime.resultTabs.value = tabRuntime.resultTabs.peek().filter((existing) => existing.id !== resultTab.id);
      if (tabRuntime.activeResultId.peek() === resultTab.id) tabRuntime.activeResultId.value = RUN_REPORT_VIEW;
    }
    const entry = entries[statementIndex];
    entry.hasResultSet = hasResultSet;
    entry.rowsReturned = hasResultSet ? summary?.rowsReturned ?? 0 : 0;
    entry.rowsAffected = succeeded && !hasResultSet ? summary?.rowsAffected ?? 0 : 0;
    entry.durationMs = succeeded && summary ? summary.durationMs : performance.now() - statementStartedAt;
    entry.resultId = isKept ? resultTab.id : null;

    if (succeeded) return { status: "done" };
    return {
      status: errorEvent?.cancelled || stoppedFromOutside ? "cancelled" : "failed",
      message: errorEvent?.message ?? "",
      sessionReset: errorEvent?.sessionReset === true,
      leftTransactionOpen: parallelLimit === null && (errorEvent?.inTransaction ?? tabRuntime.inTransaction.peek()),
    };
  };

  const cancelInFlightQueries = () => {
    for (const queryId of inFlightQueryIds) void cancelQuery(queryId).catch(() => { /* the stream reports the outcome */ });
  };
  let cancelResendTimer: ReturnType<typeof setInterval> | undefined;
  const batch = startBatch({
    statements,
    concurrency: parallelLimit ?? 1,
    onFailure: settings.onFailure,
    execute: executeStatement,
    acquireSlot: parallelLimit === null ? undefined : slotLimiterFor(profileId),
    cancelInFlight: () => {
      cancelInFlightQueries();
      cancelResendTimer = setInterval(cancelInFlightQueries, CANCEL_RESEND_INTERVAL_MS);
    },
    onStart: (statementIndex) => {
      entries[statementIndex].status = "running";
      reportChanged = true;
    },
    onSettle: (statementIndex, outcome) => {
      entries[statementIndex].status = outcome.status;
      entries[statementIndex].errorMessage = outcome.status === "done" ? "" : outcome.message ?? "";
      reportChanged = true;
      historyIsStale = true;
    },
  });
  tabRuntime.activeBatch = {
    profileId,
    cancel: () => {
      stoppedFromOutside = true;
      batch.cancel();
    },
  };
  const flushTimer = setInterval(() => {
    const now = performance.now();
    if (reportChanged || now - lastFlushAt >= ELAPSED_REFRESH_MS) flushReport(false, null);
    if (historyIsStale && now - lastHistoryBumpAt >= HISTORY_BUMP_INTERVAL_MS) {
      historyIsStale = false;
      lastHistoryBumpAt = now;
      historyVersion.value += 1;
    }
  }, REPORT_FLUSH_INTERVAL_MS);

  let stopReason: string | null = null;
  try {
    const batchEnd = await batch.finished;
    stopReason = batchEnd.stopReason;
    batchEnd.statuses.forEach((status, statementIndex) => { entries[statementIndex].status = status; });
  } finally {
    clearInterval(flushTimer);
    clearInterval(cancelResendTimer);
    // worker ids repeat between batches, so the closes must finish before the tab counts as idle
    await Promise.allSettled([...usedWorkerSessions].map((sessionId) => closeSession(sessionId)));
    // a statement sent while the tab was closing may have opened a session again
    if (!editorTabs.peek().includes(editorTab)) await closeSession(editorTab.id).catch(() => undefined);
    trimOldResults(tabRuntime, tabRuntime.activeResultId.peek() ?? "");
    flushReport(true, stopReason);
    tabRuntime.activeBatch = null;
    tabRuntime.runningQueryId.value = null;
    historyVersion.value += 1;
    showOutcome();
  }

  function showOutcome(): void {
    const totals = reportTotals(entries);
    const resultTabs = tabRuntime.resultTabs.peek();
    const somethingDidNotSucceed = totals.succeeded < totals.total;
    if (runSettings.peek().showReport || somethingDidNotSucceed || resultTabs.length === 0) {
      tabRuntime.runReportHidden.value = false;
      // the user is looking at something they picked: leave them there, but mark the report
      if (tabRuntime.userPickedView && tabRuntime.activeResultId.peek() !== RUN_REPORT_VIEW) tabRuntime.runReportAttention.value = true;
      else tabRuntime.activeResultId.value = RUN_REPORT_VIEW;
      return;
    }
    if (tabRuntime.userPickedView) return;
    const keptIds = new Set(resultTabs.map((resultTab) => resultTab.id));
    const lastKeptId = [...entries].reverse().find((entry) => entry.resultId !== null && keptIds.has(entry.resultId))?.resultId;
    tabRuntime.activeResultId.value = lastKeptId ?? resultTabs[resultTabs.length - 1].id;
  }
}

/** The server closes a connection's sessions when it is edited or deleted, so its batches must not carry on. */
export function cancelBatchesForProfile(profileId: string): void {
  for (const editorTab of editorTabs.peek()) {
    const activeBatch = runtimeFor(editorTab.id).activeBatch;
    if (activeBatch?.profileId === profileId) activeBatch.cancel();
  }
}

// closing a tab (in any way) ends its batch: nothing further may run for it
tabRemovedListeners.push((tabId) => runtimeFor(tabId).activeBatch?.cancel());
