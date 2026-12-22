import { cancelQuery, streamQuery } from "../api";
import { buildColumnTerm, buildValuesSql } from "../components/columnFilters";
import { appendWhereTerm, replaceColumnTerms } from "../components/whereTerms";
import type { CellValue, Column } from "../types";
import { dialectOf } from "./runner";
import { runtimeFor, type EditorTab, type ResultTab } from "./store";

export interface ColumnValueCount {
  value: CellValue;
  rowCount: number;
}

export interface ColumnValuesLoad {
  result: Promise<ColumnValueCount[]>;
  /**
   * Cancels the query if it is still running; the promise then rejects. Inside an open Postgres transaction it does
   * nothing (a cancelled statement would abort the user's transaction): wait for `result` instead.
   */
  cancel: () => void;
}

/**
 * Loads the most frequent values of one column of the result's original statement, filtered by the result's WHERE text
 * minus that column's own terms (the list narrows with the other columns' filters). With `searchText`, only values whose
 * text contains it (case-insensitive), searched over the whole column by the server.
 * Runs on the tab's session through the API directly (no result tab is created or replaced) and
 * occupies the tab's running slot meanwhile, so a concurrent Run cannot hit a 409.
 */
export function loadColumnValues(editorTab: EditorTab, resultTab: ResultTab, column: Pick<Column, "name" | "type">, searchText = ""): ColumnValuesLoad {
  const tabRuntime = runtimeFor(editorTab.id);
  const queryId = crypto.randomUUID();
  let isFinished = false;
  if (tabRuntime.runningQueryId.value) {
    return { result: Promise.reject(new Error("A statement is running in this tab; try again when it finishes.")), cancel: () => {} };
  }
  tabRuntime.runningQueryId.value = queryId;
  const dialect = dialectOf(editorTab);
  const otherFiltersText = replaceColumnTerms(resultTab.filter, column.name, null, dialect);
  const filterText = searchText === "" ? otherFiltersText : appendWhereTerm(
    otherFiltersText, buildColumnTerm(column.name, column.type, { operator: "contains", value: searchText }, dialect), dialect,
  );

  const result = (async () => {
    const valueCounts: ColumnValueCount[] = [];
    let failureMessage = "";
    try {
      await streamQuery(
        {
          sessionId: editorTab.id,
          queryId,
          profileId: editorTab.profileId,
          database: editorTab.database || undefined,
          sql: buildValuesSql(resultTab.originalSql, column.name, dialect, filterText),
          rowCap: 200,
        },
        (streamEvent) => {
          if (streamEvent.type === "rows") {
            for (const [value, rowCount] of streamEvent.rows) valueCounts.push({ value, rowCount: Number(rowCount) });
          } else if (streamEvent.type === "error") {
            failureMessage = streamEvent.cancelled ? "cancelled" : streamEvent.message;
          }
        },
      );
    } finally {
      isFinished = true;
      if (tabRuntime.runningQueryId.value === queryId) tabRuntime.runningQueryId.value = null;
    }
    if (failureMessage) throw new Error(failureMessage);
    return valueCounts;
  })();

  const cancel = () => {
    if (isFinished || (dialect === "postgres" && tabRuntime.inTransaction.peek())) return;
    void cancelQuery(queryId).catch(() => { /* the stream reports the outcome */ });
  };
  return { result, cancel };
}
