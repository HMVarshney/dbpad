import { isEditableColumn, withCellValue, type PendingEdits } from "../state/edits";
import type { ResultTab } from "../state/store";
import type { SelectionRectangle } from "./gridSelection";

const HINT_VISIBLE_MS = 3000;
let hintTimer: ReturnType<typeof setTimeout> | undefined;

/** Shows a short message next to the edit toolbar (auto-clears). */
export function showEditHint(resultTab: ResultTab, hintText: string): void {
  resultTab.editHint.value = hintText;
  clearTimeout(hintTimer);
  hintTimer = setTimeout(() => { resultTab.editHint.value = ""; }, HINT_VISIBLE_MS);
}

/** Sets every editable, non-deleted cell in the rectangle to NULL (new-row cells included). */
export function setSelectionToNull(resultTab: ResultTab, rectangle: SelectionRectangle): void {
  const editTarget = resultTab.editTarget.peek();
  const loadedRowCount = resultTab.rowCount.peek();
  const displayedRowCount = loadedRowCount + resultTab.pending.peek().newRows.length;
  let pending: PendingEdits = resultTab.pending.peek();
  let skippedColumns = false;
  for (let rowIndex = rectangle.firstRow; rowIndex <= Math.min(rectangle.lastRow, displayedRowCount - 1); rowIndex++) {
    if (pending.deletedRows.has(rowIndex)) continue;
    for (let columnIndex = rectangle.firstColumn; columnIndex <= rectangle.lastColumn; columnIndex++) {
      if (!isEditableColumn(editTarget, columnIndex)) { skippedColumns = true; continue; }
      pending = withCellValue(pending, resultTab.rows, rowIndex, columnIndex, null);
    }
  }
  resultTab.pending.value = pending;
  if (skippedColumns) showEditHint(resultTab, "Some selected columns are not editable and were skipped.");
}
