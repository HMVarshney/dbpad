/** Streaming a statement into a result tab, shared by single runs (runner.ts) and batch runs (batchRunner.ts). */
import { ApiError, describeEditTarget, streamQuery } from "../api";
import { sortKeysFromOrderBy } from "../components/orderBy";
import type { StreamEvent } from "../types";
import { countPendingChanges } from "./edits";
import { createTextSharer } from "./shareText";
import { resultTabsToDrop } from "./tabModel";
import { findProfile, type EditorTab, type ResultTab, type TabRuntime } from "./store";

const ROW_COUNT_FLUSH_INTERVAL_MS = 120;

export function kindOf(editorTab: EditorTab) {
  return findProfile(editorTab.profileId)?.kind ?? "postgres";
}

/** Where a statement runs: the tab's own session, or a batch worker's. */
export interface RunTarget {
  sessionId: string;
  profileId: string;
  database: string;
}

export function tabTarget(editorTab: EditorTab): RunTarget {
  return { sessionId: editorTab.id, profileId: editorTab.profileId, database: editorTab.database };
}

/**
 * Streams one statement into `resultTab`. Resolves true on success, false on error/cancel.
 * Only statements on the tab's own session change the tab's transaction state.
 */
export async function streamIntoResult(
  editorTab: EditorTab, tabRuntime: TabRuntime, resultTab: ResultTab, queryId: string, target: RunTarget,
  onColumns?: () => void,
): Promise<boolean> {
  const isTabSession = target.sessionId === editorTab.id;
  let succeeded = false;
  const shareText = createTextSharer();
  const flushRowCount = () => {
    resultTab.rowCount.value = resultTab.rows.length;
    resultTab.elapsedMs.value = performance.now() - resultTab.startedAt;
  };
  const flushTimer = setInterval(flushRowCount, ROW_COUNT_FLUSH_INTERVAL_MS);

  const handleEvent = (streamEvent: StreamEvent) => {
    switch (streamEvent.type) {
      case "columns":
        if (editorTab.kind === "table" && editorTab.table) {
          // the sort arrows follow the ORDER BY text
          resultTab.sort = sortKeysFromOrderBy(editorTab.table.orderBy, streamEvent.columns);
        }
        resultTab.columns.value = streamEvent.columns;
        if (streamEvent.columns.length > 0) onColumns?.();
        break;
      case "rows":
        for (const row of streamEvent.rows) {
          shareText(row);
          resultTab.rows.push(row);
        }
        break;
      case "done":
        if (isTabSession) tabRuntime.inTransaction.value = streamEvent.summary.inTransaction;
        resultTab.summary.value = streamEvent.summary;
        resultTab.elapsedMs.value = streamEvent.summary.durationMs;
        resultTab.previous = null;
        resultTab.state.value = "done";
        succeeded = true;
        break;
      case "error":
        resultTab.previous = null;
        if (isTabSession) {
          if (streamEvent.sessionReset) tabRuntime.inTransaction.value = false;
          else if (streamEvent.inTransaction !== undefined) tabRuntime.inTransaction.value = streamEvent.inTransaction;
        }
        resultTab.error.value = streamEvent;
        resultTab.state.value = streamEvent.cancelled ? "cancelled" : "error";
        break;
    }
  };

  try {
    await streamQuery(
      {
        sessionId: target.sessionId,
        queryId,
        profileId: target.profileId,
        database: target.database || undefined,
        sql: resultTab.sql,
        rowCap: resultTab.rowCap,
      },
      handleEvent,
    );
    if (resultTab.state.value === "running") {
      resultTab.error.value = {
        message: "The connection closed before the query finished.",
        cancelled: false, sessionReset: false, readOnlyBlocked: false,
      };
      resultTab.state.value = "error";
    }
  } catch (requestError) {
    const message = requestError instanceof ApiError || requestError instanceof Error
      ? requestError.message : String(requestError);
    resultTab.error.value = { message, cancelled: false, sessionReset: false, readOnlyBlocked: false };
    resultTab.state.value = "error";
  } finally {
    resultTab.previous = null;
    clearInterval(flushTimer);
    flushRowCount();
  }
  return succeeded;
}

/** Postgres only: asks the server whether the finished result can be edited and stores the answer on the tab. */
export async function loadEditTarget(editorTab: EditorTab, resultTab: ResultTab, target: RunTarget): Promise<void> {
  if (kindOf(editorTab) !== "postgres") return;
  if (!resultTab.summary.value?.hasResultSet || resultTab.columns.value.length === 0) return;
  try {
    resultTab.editTarget.value = await describeEditTarget({
      sessionId: target.sessionId,
      profileId: target.profileId,
      database: target.database || undefined,
      columns: resultTab.columns.value,
    });
  } catch (requestError) {
    const message = requestError instanceof Error ? requestError.message : String(requestError);
    resultTab.editTarget.value = { editable: false, reason: message };
  }
}

/** Drops the oldest finished, unpinned, unedited result tabs beyond the kept limit (results can hold thousands of rows). */
export function trimOldResults(tabRuntime: TabRuntime, newestResultId: string): void {
  const droppedIds = new Set(resultTabsToDrop(tabRuntime.resultTabs.value.map((resultTab) => ({
    id: resultTab.id,
    pinned: resultTab.pinned.value,
    // a result the user picked during a batch is not dropped from under them
    running: resultTab.state.value === "running" || (tabRuntime.userPickedView && resultTab.id === tabRuntime.activeResultId.peek()),
    pendingChanges: countPendingChanges([resultTab]),
    cells: resultTab.rows.length * resultTab.columns.peek().length,
  })), newestResultId));
  if (droppedIds.size > 0) tabRuntime.resultTabs.value = tabRuntime.resultTabs.value.filter((resultTab) => !droppedIds.has(resultTab.id));
}

export const TRANSACTION_END_PATTERN = /^\s*(commit|rollback|end|abort)\b/i;
