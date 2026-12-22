import type { CellValue, Column } from "../types";
import { formatCell } from "./cellFormat";

// ---- Grid geometry: the one place to tune sizes (colours live in tailwind.config.js under `grid`). ----
export const ROW_HEIGHT = 24;
export const HEADER_HEIGHT = 24;
/** Empty space after the last row, so it can be scrolled clear of the floating row-count pill and status chips. */
export const GRID_BOTTOM_CLEARANCE = 44;
export const ROW_NUMBER_WIDTH = 40;
export const FALLBACK_COLUMN_WIDTH = 120;
export const MIN_RESIZE_WIDTH = 50;
/** Default widths (DataGrip auto-fits the first page and caps the column). */
export const MIN_DEFAULT_WIDTH = 50;
export const MAX_DEFAULT_WIDTH = 300;
/** Double-click on the header edge may go wider than the default cap. */
export const MAX_AUTOFIT_WIDTH = 800;
/** DataGrip's first page is 500 rows. */
export const DEFAULT_SAMPLE_ROWS = 500;
export const AUTOFIT_SAMPLE_ROWS = 1000;

/** px-2 (8 px) on both sides + the 1 px grid line + 2 px slack so a full-width value never ellipsizes. */
export const CELL_HORIZONTAL_PADDING = 19;
/** Header chrome around the name: kind icon + gap, padding, funnel, room for "▲2". */
export const HEADER_CHROME_WIDTH = 16 + 16 + 16 + 24;
const TEMPORAL_TYPE_PATTERN = /(^|[^a-z])(timestamp|date|datetime|time|interval)/i;
/** Widest realistic rendering of a timestamp with micros and offset; used when no rows are loaded to sample. */
const TEMPORAL_TEMPLATE = "2026-12-19 00:00:00.000000 +00:00";

export function isTemporalType(columnType: string): boolean {
  return TEMPORAL_TYPE_PATTERN.test(columnType);
}

export interface TextMeasurer {
  measureCell(text: string): number;
  measureHeaderName(text: string): number;
  measureHeaderType(text: string): number;
}

let sharedCanvasContext: CanvasRenderingContext2D | null = null;

function canvasContext(): CanvasRenderingContext2D {
  if (!sharedCanvasContext) {
    sharedCanvasContext = document.createElement("canvas").getContext("2d");
    if (!sharedCanvasContext) throw new Error("2d canvas is unavailable");
  }
  return sharedCanvasContext;
}

/** Measures text with canvas using the grid's real computed font (cells) and the header fonts. */
export function createTextMeasurer(gridElement: HTMLElement): TextMeasurer {
  const gridStyle = getComputedStyle(gridElement);
  const cellFont = `${gridStyle.fontStyle} ${gridStyle.fontWeight} ${gridStyle.fontSize} ${gridStyle.fontFamily}`;
  const sansFamily = getComputedStyle(document.body).fontFamily;
  const headerNameFont = `500 12px ${sansFamily}`;
  const headerTypeFont = `11px ${sansFamily}`;
  const context = canvasContext();
  const measureWithFont = (font: string, text: string): number => {
    context.font = font;
    return context.measureText(text).width;
  };
  return {
    measureCell: (text) => measureWithFont(cellFont, text),
    measureHeaderName: (text) => measureWithFont(headerNameFont, text),
    measureHeaderType: (text) => measureWithFont(headerTypeFont, text),
  };
}

/** Width of the single-line header: kind icon, name, optional muted type, funnel and sort chrome. */
export function headerWidth(columnDefinition: Column, textMeasurer: TextMeasurer, showTypes: boolean): number {
  const typeWidth = showTypes ? textMeasurer.measureHeaderType(columnDefinition.type) + 6 : 0;
  return textMeasurer.measureHeaderName(columnDefinition.name) + typeWidth + HEADER_CHROME_WIDTH;
}

function widestCell(
  rows: readonly CellValue[][], columnIndex: number, columnType: string, sampleRowCount: number, textMeasurer: TextMeasurer,
): number {
  let widest = 0;
  const rowLimit = Math.min(sampleRowCount, rows.length);
  for (let rowIndex = 0; rowIndex < rowLimit; rowIndex++) {
    const cellWidth = textMeasurer.measureCell(formatCell(rows[rowIndex][columnIndex] ?? null, columnType).text);
    if (cellWidth > widest) widest = cellWidth;
  }
  return widest + CELL_HORIZONTAL_PADDING;
}

/**
 * The width rule shared by defaults and auto-fit: the wider of header and content, clamped to [minimumWidth, maximumWidth].
 * A temporal column with no sampled rows reserves a full timestamp.
 */
export function fitWidth(
  headerContentWidth: number, cellContentWidth: number, sampledRowCount: number, columnType: string,
  textMeasurer: TextMeasurer, minimumWidth: number, maximumWidth: number,
): number {
  const temporalFallback = sampledRowCount === 0 && isTemporalType(columnType)
    ? textMeasurer.measureCell(TEMPORAL_TEMPLATE) + CELL_HORIZONTAL_PADDING : 0;
  return Math.round(Math.min(maximumWidth, Math.max(minimumWidth, headerContentWidth, cellContentWidth, temporalFallback)));
}

/** Default width: header name + the first page of rows, canvas-measured, 50–300 px. */
export function defaultColumnWidths(
  columns: readonly Column[], rows: readonly CellValue[][], textMeasurer: TextMeasurer, showTypes = false,
): number[] {
  const sampledRowCount = Math.min(DEFAULT_SAMPLE_ROWS, rows.length);
  return columns.map((columnDefinition, columnIndex) => fitWidth(
    headerWidth(columnDefinition, textMeasurer, showTypes),
    widestCell(rows, columnIndex, columnDefinition.type, DEFAULT_SAMPLE_ROWS, textMeasurer),
    sampledRowCount, columnDefinition.type, textMeasurer, MIN_DEFAULT_WIDTH, MAX_DEFAULT_WIDTH,
  ));
}

/** Double-click on a header edge: fit header + up to the first 1,000 loaded rows. */
export function autoFitColumnWidth(
  columnDefinition: Column, columnIndex: number, rows: readonly CellValue[][], textMeasurer: TextMeasurer, showTypes = false,
): number {
  return fitWidth(
    headerWidth(columnDefinition, textMeasurer, showTypes),
    widestCell(rows, columnIndex, columnDefinition.type, AUTOFIT_SAMPLE_ROWS, textMeasurer),
    Math.min(AUTOFIT_SAMPLE_ROWS, rows.length), columnDefinition.type, textMeasurer, MIN_RESIZE_WIDTH, MAX_AUTOFIT_WIDTH,
  );
}

/** Index of the column under a content-space x (row-number gutter included); clamped to valid columns. */
export function columnAtContentX(contentX: number, columnWidths: readonly number[], columnCount: number): number {
  let columnStart = ROW_NUMBER_WIDTH;
  for (let columnIndex = 0; columnIndex < columnCount; columnIndex++) {
    columnStart += columnWidths[columnIndex] ?? FALLBACK_COLUMN_WIDTH;
    if (contentX < columnStart) return columnIndex;
  }
  return Math.max(0, columnCount - 1);
}
