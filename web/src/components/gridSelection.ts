import type { CellValue, Column } from "../types";
import { clipboardText } from "./cellFormat";

export interface CellPosition {
  rowIndex: number;
  columnIndex: number;
}

/** Inclusive rectangle of selected cells. */
export interface SelectionRectangle {
  firstRow: number;
  lastRow: number;
  firstColumn: number;
  lastColumn: number;
}

export interface GridSelection {
  /** Where the drag / shift-extend started. */
  anchorCell: CellPosition;
  /** The cell with the outline; the value viewer shows it. */
  activeCell: CellPosition;
  rectangle: SelectionRectangle;
}

export function rectangleBetween(firstCell: CellPosition, secondCell: CellPosition): SelectionRectangle {
  return {
    firstRow: Math.min(firstCell.rowIndex, secondCell.rowIndex),
    lastRow: Math.max(firstCell.rowIndex, secondCell.rowIndex),
    firstColumn: Math.min(firstCell.columnIndex, secondCell.columnIndex),
    lastColumn: Math.max(firstCell.columnIndex, secondCell.columnIndex),
  };
}

export function singleCellSelection(cell: CellPosition): GridSelection {
  return { anchorCell: cell, activeCell: cell, rectangle: rectangleBetween(cell, cell) };
}

/** Keeps the anchor of `previousSelection` (or the cell itself) and extends the rectangle to `cell`. */
export function extendedSelection(previousSelection: GridSelection | null, cell: CellPosition): GridSelection {
  const anchorCell = previousSelection?.anchorCell ?? cell;
  return { anchorCell, activeCell: cell, rectangle: rectangleBetween(anchorCell, cell) };
}

/** Whole rows from `anchorRow` to `focusRow`. */
export function rowSelection(anchorRow: number, focusRow: number, columnCount: number): GridSelection {
  return {
    anchorCell: { rowIndex: anchorRow, columnIndex: 0 },
    activeCell: { rowIndex: focusRow, columnIndex: 0 },
    rectangle: {
      firstRow: Math.min(anchorRow, focusRow), lastRow: Math.max(anchorRow, focusRow),
      firstColumn: 0, lastColumn: columnCount - 1,
    },
  };
}

/** Whole columns (all loaded rows) from `anchorColumn` to `focusColumn`. */
export function columnSelection(anchorColumn: number, focusColumn: number, rowCount: number): GridSelection {
  return {
    anchorCell: { rowIndex: 0, columnIndex: anchorColumn },
    activeCell: { rowIndex: 0, columnIndex: focusColumn },
    rectangle: {
      firstRow: 0, lastRow: rowCount - 1,
      firstColumn: Math.min(anchorColumn, focusColumn), lastColumn: Math.max(anchorColumn, focusColumn),
    },
  };
}

export function selectAllSelection(rowCount: number, columnCount: number): GridSelection {
  return {
    anchorCell: { rowIndex: 0, columnIndex: 0 },
    activeCell: { rowIndex: 0, columnIndex: 0 },
    rectangle: { firstRow: 0, lastRow: rowCount - 1, firstColumn: 0, lastColumn: columnCount - 1 },
  };
}

export function selectedRowCount(rectangle: SelectionRectangle): number {
  return rectangle.lastRow - rectangle.firstRow + 1;
}

export function selectedColumnCount(rectangle: SelectionRectangle): number {
  return rectangle.lastColumn - rectangle.firstColumn + 1;
}

/** TSV of the rectangle, built in one pass (no per-row intermediates beyond the field array). */
export function buildTsv(
  rows: readonly CellValue[][], columns: readonly Column[], rectangle: SelectionRectangle, includeHeader: boolean,
): string {
  const lastLoadedRow = Math.min(rectangle.lastRow, rows.length - 1);
  const lastColumn = Math.min(rectangle.lastColumn, columns.length - 1);
  const lines: string[] = [];
  if (includeHeader) {
    const headerFields: string[] = [];
    for (let columnIndex = rectangle.firstColumn; columnIndex <= lastColumn; columnIndex++) {
      headerFields.push(columns[columnIndex].name.replace(/[\t\r\n]/g, " "));
    }
    lines.push(headerFields.join("\t"));
  }
  for (let rowIndex = rectangle.firstRow; rowIndex <= lastLoadedRow; rowIndex++) {
    const rowValues = rows[rowIndex];
    const rowFields: string[] = [];
    for (let columnIndex = rectangle.firstColumn; columnIndex <= lastColumn; columnIndex++) {
      rowFields.push(clipboardText(rowValues[columnIndex] ?? null));
    }
    lines.push(rowFields.join("\t"));
  }
  return lines.join("\n");
}

/** Writes to the clipboard, falling back to execCommand where the async API is blocked (WKWebView quirks). */
export async function writeClipboardText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    return;
  } catch {
    /* fall through to the legacy path */
  }
  const scratchArea = document.createElement("textarea");
  scratchArea.value = text;
  scratchArea.style.position = "fixed";
  scratchArea.style.opacity = "0";
  document.body.appendChild(scratchArea);
  scratchArea.select();
  document.execCommand("copy");
  scratchArea.remove();
}
