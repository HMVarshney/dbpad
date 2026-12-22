import type { ResultTab } from "../state/store";

/** `1-500 of 1000+` (the `+` when the row cap cut the result), `0 rows` when empty. Rows are always shown from 1: no paging. */
export function pagingLabel(rowCount: number, truncated: boolean): string {
  if (rowCount === 0) return "0 rows";
  return `1-${rowCount.toLocaleString()} of ${rowCount.toLocaleString()}${truncated ? "+" : ""}`;
}

/** DataGrip's `500 rows retrieved starting from 1 in 123 ms`; only the total time is measured (no execution/fetching split). */
export function retrievedLabel(rowCount: number, elapsedMs: number): string {
  return `${rowCount.toLocaleString()} ${rowCount === 1 ? "row" : "rows"} retrieved starting from 1 in ${Math.round(elapsedMs)} ms`;
}

export function pagingText(resultTab: ResultTab): string {
  return pagingLabel(resultTab.rowCount.value, resultTab.summary.value?.truncated === true);
}
