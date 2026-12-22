import type { CellValue, Column, EditTarget, RowChange } from "../types";
import { confirmDialog } from "./dialogs";
import type { ResultTab } from "./store";

/** A row the user added; `cells` only holds columns the user filled in (absent = DEFAULT). */
export interface NewRowDraft {
  draftId: string;
  cells: ReadonlyMap<number, CellValue>;
}

/**
 * Uncommitted edits of one result. Row indexes refer to the loaded rows; new rows are displayed after them.
 * Immutable: every change replaces the object so signals notice.
 */
export interface PendingEdits {
  /** rowIndex -> (columnIndex -> new value) */
  updatedCells: ReadonlyMap<number, ReadonlyMap<number, CellValue>>;
  deletedRows: ReadonlySet<number>;
  newRows: readonly NewRowDraft[];
}

export function emptyPendingEdits(): PendingEdits {
  return { updatedCells: new Map(), deletedRows: new Set(), newRows: [] };
}

/** Number of RowChanges the pending edits produce (a row both edited and deleted counts once). */
export function pendingChangeCount(pending: PendingEdits): number {
  let changedRows = pending.deletedRows.size + pending.newRows.length;
  for (const updatedRowIndex of pending.updatedCells.keys()) {
    if (!pending.deletedRows.has(updatedRowIndex)) changedRows += 1;
  }
  return changedRows;
}

export function formatChangeCount(changeCount: number): string {
  return `${changeCount} change${changeCount === 1 ? "" : "s"}`;
}

// ---------- editability ----------

export function isEditableColumn(target: EditTarget | null, columnIndex: number): boolean {
  return target !== null && target.editable && target.columnNames?.[columnIndex] !== undefined;
}

// ---------- value conversion ----------

const JSON_COLUMN_TYPE_PATTERN = /json|^_|\[\]$/i;

function isJsonLikeColumn(columnType: string, originalValue: CellValue | undefined): boolean {
  return (typeof originalValue === "object" && originalValue !== null) || JSON_COLUMN_TYPE_PATTERN.test(columnType);
}

/** Text shown in the inline editor for a cell value (NULL → empty; objects/arrays → JSON). */
export function editorTextFor(cellValue: CellValue | undefined): string {
  if (cellValue === null || cellValue === undefined) return "";
  return typeof cellValue === "object" ? JSON.stringify(cellValue) : String(cellValue);
}

/**
 * Converts the text typed into a cell into the value to send. JSON-ish columns (jsonb, arrays, or a cell that
 * currently holds an object/array) send the parsed JSON if the text parses, else the raw string.
 */
export function parseEditedText(editedText: string, columnType: string, originalValue: CellValue | undefined): CellValue {
  if (isJsonLikeColumn(columnType, originalValue) && editedText.trim() !== "") {
    try {
      return JSON.parse(editedText) as CellValue;
    } catch {
      /* not JSON: send the raw string */
    }
  }
  return editedText;
}

function sameCellValue(firstValue: CellValue | undefined, secondValue: CellValue | undefined): boolean {
  return JSON.stringify(firstValue ?? null) === JSON.stringify(secondValue ?? null);
}

// ---------- reading the effective value of a cell ----------

export type CellEditState = "unchanged" | "edited" | "new-row";

export interface EffectiveCell {
  value: CellValue;
  state: CellEditState;
  /** New-row cell the user has not filled in (DEFAULT). */
  isDefault: boolean;
}

export function effectiveCell(
  resultRows: readonly CellValue[][], pending: PendingEdits, rowIndex: number, columnIndex: number,
): EffectiveCell {
  if (rowIndex >= resultRows.length) {
    const draftRow = pending.newRows[rowIndex - resultRows.length];
    const draftValue = draftRow?.cells.get(columnIndex);
    return { value: draftValue ?? null, state: "new-row", isDefault: draftValue === undefined };
  }
  const updatedValues = pending.updatedCells.get(rowIndex);
  if (updatedValues?.has(columnIndex)) {
    return { value: updatedValues.get(columnIndex) ?? null, state: "edited", isDefault: false };
  }
  return { value: resultRows[rowIndex][columnIndex] ?? null, state: "unchanged", isDefault: false };
}

// ---------- mutations (all return a new PendingEdits) ----------

export function withCellValue(
  pending: PendingEdits, resultRows: readonly CellValue[][], rowIndex: number, columnIndex: number, newValue: CellValue,
): PendingEdits {
  if (rowIndex >= resultRows.length) {
    const draftIndex = rowIndex - resultRows.length;
    return {
      ...pending,
      newRows: pending.newRows.map((draftRow, index) => {
        if (index !== draftIndex) return draftRow;
        return { ...draftRow, cells: new Map(draftRow.cells).set(columnIndex, newValue) };
      }),
    };
  }
  const updatedCells = new Map(pending.updatedCells);
  const rowValues = new Map(updatedCells.get(rowIndex) ?? []);
  if (sameCellValue(newValue, resultRows[rowIndex][columnIndex])) rowValues.delete(columnIndex);
  else rowValues.set(columnIndex, newValue);
  if (rowValues.size === 0) updatedCells.delete(rowIndex);
  else updatedCells.set(rowIndex, rowValues);
  return { ...pending, updatedCells };
}

/** Clears a new-row cell back to DEFAULT. */
export function withDraftCellCleared(
  pending: PendingEdits, resultRowCount: number, rowIndex: number, columnIndex: number,
): PendingEdits {
  const draftIndex = rowIndex - resultRowCount;
  return {
    ...pending,
    newRows: pending.newRows.map((draftRow, index) => {
      if (index !== draftIndex) return draftRow;
      const cells = new Map(draftRow.cells);
      cells.delete(columnIndex);
      return { ...draftRow, cells };
    }),
  };
}

export function withNewRow(pending: PendingEdits): PendingEdits {
  return { ...pending, newRows: [...pending.newRows, { draftId: crypto.randomUUID(), cells: new Map() }] };
}

/** Marks loaded rows in [firstRow, lastRow] for deletion and drops new rows in that range. */
export function withRowsDeleted(
  pending: PendingEdits, resultRowCount: number, firstRow: number, lastRow: number,
): PendingEdits {
  const deletedRows = new Set(pending.deletedRows);
  for (let rowIndex = firstRow; rowIndex <= Math.min(lastRow, resultRowCount - 1); rowIndex++) deletedRows.add(rowIndex);
  const newRows = pending.newRows.filter((_draftRow, draftIndex) => {
    const displayedRowIndex = resultRowCount + draftIndex;
    return displayedRowIndex < firstRow || displayedRowIndex > lastRow;
  });
  return { ...pending, deletedRows, newRows };
}

/** Reverts everything pending for one displayed row (edits, deletion mark, or the new row itself). */
export function withRowReverted(pending: PendingEdits, resultRowCount: number, rowIndex: number): PendingEdits {
  if (rowIndex >= resultRowCount) {
    const draftIndex = rowIndex - resultRowCount;
    return { ...pending, newRows: pending.newRows.filter((_draftRow, index) => index !== draftIndex) };
  }
  const updatedCells = new Map(pending.updatedCells);
  updatedCells.delete(rowIndex);
  const deletedRows = new Set(pending.deletedRows);
  deletedRows.delete(rowIndex);
  return { ...pending, updatedCells, deletedRows };
}

export function rowHasPendingChange(pending: PendingEdits, resultRowCount: number, rowIndex: number): boolean {
  return rowIndex >= resultRowCount || pending.updatedCells.has(rowIndex) || pending.deletedRows.has(rowIndex);
}

// ---------- building the API payload ----------

/** Table column name for each result column index, only for columns present in `target.columnNames`. */
function tableColumnName(target: EditTarget, columnIndex: number): string | undefined {
  return target.columnNames?.[columnIndex];
}

function originalKeyOf(target: EditTarget, resultRow: readonly CellValue[]): Record<string, unknown> {
  const keyColumnNames = target.keyColumns ?? [];
  const resultColumnIndexes = Object.keys(target.columnNames ?? {}).map(Number);
  const key: Record<string, unknown> = {};
  for (const keyColumnName of keyColumnNames) {
    const keyColumnIndex = resultColumnIndexes.find((columnIndex) => tableColumnName(target, columnIndex) === keyColumnName);
    if (keyColumnIndex === undefined) throw new Error(`Primary key column "${keyColumnName}" is not in the result.`);
    key[keyColumnName] = resultRow[keyColumnIndex] ?? null;
  }
  return key;
}

/**
 * One RowChange per modified/new/deleted row. Updates and deletes come first in row order, then inserts.
 * `key` holds the ORIGINAL primary-key values; a row both edited and deleted becomes just a delete.
 */
export function buildRowChanges(
  target: EditTarget, resultRows: readonly CellValue[][], pending: PendingEdits,
): RowChange[] {
  const changedRowIndexes = [...new Set([...pending.updatedCells.keys(), ...pending.deletedRows])].sort(
    (firstIndex, secondIndex) => firstIndex - secondIndex,
  );
  const rowChanges: RowChange[] = [];
  for (const rowIndex of changedRowIndexes) {
    const resultRow = resultRows[rowIndex];
    if (!resultRow) continue;
    if (pending.deletedRows.has(rowIndex)) {
      rowChanges.push({ kind: "delete", key: originalKeyOf(target, resultRow) });
      continue;
    }
    const values: Record<string, unknown> = {};
    for (const [columnIndex, newValue] of pending.updatedCells.get(rowIndex) ?? []) {
      const columnName = tableColumnName(target, columnIndex);
      if (columnName !== undefined) values[columnName] = newValue;
    }
    rowChanges.push({ kind: "update", key: originalKeyOf(target, resultRow), values });
  }
  for (const draftRow of pending.newRows) {
    const values: Record<string, unknown> = {};
    for (const [columnIndex, newValue] of draftRow.cells) {
      const columnName = tableColumnName(target, columnIndex);
      if (columnName !== undefined) values[columnName] = newValue;
    }
    rowChanges.push({ kind: "insert", values });
  }
  return rowChanges;
}

export function columnTypeAt(columns: readonly Column[], columnIndex: number): string {
  return columns[columnIndex]?.type ?? "";
}

// ---------- result-tab level helpers ----------

/** Confirms discarding pending edits of the given result tabs; true when there is nothing to lose or the user agrees. */
export async function confirmDiscardPending(resultTabs: readonly ResultTab[]): Promise<boolean> {
  const totalChanges = countPendingChanges(resultTabs);
  if (totalChanges === 0) return true;
  return confirmDialog({
    title: "Discard pending changes",
    message: `Discard ${totalChanges} pending change${totalChanges === 1 ? "" : "s"}?`,
    confirmLabel: "Discard",
    destructive: true,
  });
}

export function countPendingChanges(resultTabs: readonly ResultTab[]): number {
  let totalChanges = 0;
  for (const resultTab of resultTabs) totalChanges += pendingChangeCount(resultTab.pending.peek());
  return totalChanges;
}
