import { linkClickLabel } from "../platform";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { ArrowUpRight, ChevronsUpDown, Columns3, Funnel, Key, Link, Undo2 } from "lucide-preact";
import { showContextMenu, type ContextMenuItem } from "./explorer/ContextMenu";
import { useVirtualizer } from "@tanstack/react-virtual";
import type { CellValue } from "../types";
import type { ResultTab } from "../state/store";
import {
  columnTypeAt, editorTextFor, effectiveCell, isEditableColumn, parseEditedText, rowHasPendingChange,
  withCellValue, withDraftCellCleared, withRowReverted,
} from "../state/edits";
import { formatCell, type CellKind } from "./cellFormat";
import { columnKindOf, type ColumnKind } from "./columnKind";
import { showColumnTypesInHeader } from "../state/gridSettings";
import { clearPendingGridScroll, pendingGridScroll, rememberGridScroll } from "../state/gridScroll";
import { CellEditor } from "./CellEditor";
import { setSelectionToNull, showEditHint } from "./gridEditing";
import {
  autoFitColumnWidth, columnAtContentX, createTextMeasurer, defaultColumnWidths,
  FALLBACK_COLUMN_WIDTH, HEADER_HEIGHT, GRID_BOTTOM_CLEARANCE, MIN_RESIZE_WIDTH, ROW_HEIGHT, ROW_NUMBER_WIDTH,
} from "./gridMeasure";
import {
  buildTsv, columnSelection, extendedSelection, rowSelection, selectAllSelection, singleCellSelection,
  writeClipboardText, type CellPosition, type GridSelection, type SelectionRectangle,
} from "./gridSelection";

export type { CellPosition, GridSelection };

const AUTOSCROLL_INTERVAL_MS = 30;
const AUTOSCROLL_MAX_STEP = 40;

type DragMode = "cells" | "rows";

/** Text colour of a cell by value kind (tokens in tailwind.config.js). */
const CELL_KIND_CLASS: Record<CellKind, string> = {
  null: "text-grid-null",
  empty: "",
  number: "text-grid-number",
  boolean: "text-grid-boolean",
  text: "",
  json: "",
  binary: "text-grid-muted",
  temporal: "",
};

const COLUMN_KIND_ICON_CLASS: Record<ColumnKind, string> = {
  primary: "text-grid-keyIcon",
  foreign: "text-grid-linkIcon",
  plain: "text-grid-muted",
};
const COLUMN_KIND_LABEL: Record<ColumnKind, string> = { primary: "Primary key", foreign: "Foreign key", plain: "" };

interface EditingCell extends CellPosition {
  initialText: string;
  baselineText: string;
}

/** Foreign-key navigation of a result (Postgres, when the result columns have provenance and the keys are loaded). */
export interface GridForeignKeyNavigation {
  /** undefined: the column is in no outgoing key (or the cell is NULL / not loaded); else whether the key can be followed. */
  linkStateOf: (rowIndex: number, columnIndex: number) => { ok: true } | { ok: false; reason: string } | undefined;
  follow: (rowIndex: number, columnIndex: number) => void;
  menuItemsFor: (rowIndex: number, columnIndex: number) => ContextMenuItem[];
}

interface GridProps {
  /** Link arrows on hover, Cmd/Ctrl+click and the cell context menu. */
  foreignKeyNavigation?: GridForeignKeyNavigation;
  /** Extra context-menu items for the selected rectangle (Copy as …, Export data…), appended after the key items. */
  selectionMenuItems?: (rectangle: SelectionRectangle) => ContextMenuItem[];
  resultTab: ResultTab;
  selection: GridSelection | null;
  onSelectionChange: (selection: GridSelection | null) => void;
  /** Header click: plain replaces the sort, shift adds a key. */
  onHeaderSort: (columnIndex: number, additive: boolean) => void;
  /** Funnel click: the parent owns the popover (it must live outside this keyboard/mouse-capturing container). */
  onToggleColumnFilter: (columnIndex: number, anchorRect: DOMRect) => void;
  /** Whether the WHERE text has a term about this column (lights the header funnel). */
  columnHasFilterTerm?: (columnIndex: number) => boolean;
  /** The scroll container scrolled: the parent closes the popover, since its anchor moved. */
  onGridScroll: () => void;
  /** Id the scroll position is remembered under (the live result, even while a replaced one is shown). */
  scrollMemoryId?: string;
  /** Showing a replaced result while its re-query runs. */
  dimmed?: boolean;
  /** Column whose filter popover is open. */
  filterPopoverColumnIndex: number | null;
  /** Funnels are disabled while a statement runs (the values query needs the tab's session). */
  filtersDisabled: boolean;
  /** Number of outgoing foreign keys a column takes part in (header link icon). */
  outgoingKeyCountOf?: (columnIndex: number) => number;
  /** Headers without the filter funnel and the sort affordance (Redis key tabs: there is no query to re-run). */
  plainHeaders?: boolean;
  /** Space kept after the last row (room for the floating pill); embedded grids that have no pill pass 0. */
  bottomClearance?: number;
}

export function Grid({
  resultTab, selection, onSelectionChange, onHeaderSort, onToggleColumnFilter, columnHasFilterTerm, onGridScroll, scrollMemoryId, dimmed = false,
  filterPopoverColumnIndex, filtersDisabled, foreignKeyNavigation, selectionMenuItems, outgoingKeyCountOf, plainHeaders = false,
  bottomClearance = GRID_BOTTOM_CLEARANCE,
}: GridProps) {
  const showTypes = showColumnTypesInHeader.value;
  const scrollRef = useRef<HTMLDivElement>(null);
  // A resize drag that ends over the same header would otherwise also fire the header's click (sort).
  const suppressHeaderClickRef = useRef(false);

  const columnDefinitions = resultTab.columns.value;
  const loadedRowCount = resultTab.rowCount.value;
  const editTarget = resultTab.editTarget.value;
  const pending = resultTab.pending.value;
  // pending new rows are displayed after the loaded rows and take part in selection/scrolling like any row
  const rowCount = loadedRowCount + pending.newRows.length;
  const [editingCell, setEditingCell] = useState<EditingCell | null>(null);
  const columnWidths = resultTab.columnWidths.value;
  const resultState = resultTab.state.value;
  // Rows are read straight from the streamed arrays: no per-row wrapper
  // objects and no copies, so memory stays close to the size of the data.
  // resultTab.rows grows while streaming; rowCount (throttled) drives renders.
  const resultRows: CellValue[][] = resultTab.rows;
  const columnCount = columnDefinitions.length;
  const hasLoadedRows = loadedRowCount > 0;

  // Default widths are computed once the first rows (or the end of an empty result) are known.
  useLayoutEffect(() => {
    if (columnCount === 0 || !scrollRef.current) return;
    if (resultTab.columnWidths.peek().length === columnCount) return;
    if (!hasLoadedRows && resultState === "running") return;
    resultTab.columnWidths.value = defaultColumnWidths(
      columnDefinitions, resultTab.rows, createTextMeasurer(scrollRef.current), showColumnTypesInHeader.peek(),
    );
  }, [columnDefinitions, hasLoadedRows, resultState]);

  const rowVirtualizer = useVirtualizer({
    count: rowCount,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    overscan: 12,
    // the sticky header covers the top rows' band; keep scrollToIndex from landing under it
    scrollPaddingEnd: HEADER_HEIGHT,
  });
  const columnVirtualizer = useVirtualizer({
    horizontal: true,
    count: columnCount,
    getScrollElement: () => scrollRef.current,
    estimateSize: (columnIndex) => columnWidths[columnIndex] ?? FALLBACK_COLUMN_WIDTH,
    overscan: 3,
    // sticky row-number column occupies the left edge
    paddingStart: ROW_NUMBER_WIDTH,
    scrollPaddingStart: ROW_NUMBER_WIDTH,
  });
  // estimateSize is not part of the virtualizer's measurement memo, so a width change must invalidate it.
  useLayoutEffect(() => { columnVirtualizer.measure(); }, [columnWidths]);

  // Keep the scroll position across re-queries (sort, ORDER BY, WHERE, filters, reload): restore the replaced
  // result's position as soon as enough rows have streamed in to reach it. A user scroll cancels the restore.
  const scrollKey = scrollMemoryId ?? resultTab.id;
  const contentHeight = rowVirtualizer.getTotalSize();
  const contentWidth = columnVirtualizer.getTotalSize();
  useLayoutEffect(() => {
    const scrollElement = scrollRef.current;
    const pendingPosition = pendingGridScroll(scrollKey);
    if (!scrollElement || !pendingPosition) return;
    const reachableTop = Math.min(pendingPosition.top, scrollElement.scrollHeight - scrollElement.clientHeight);
    const reachableLeft = Math.min(pendingPosition.left, scrollElement.scrollWidth - scrollElement.clientWidth);
    scrollElement.scrollTop = Math.max(0, reachableTop);
    scrollElement.scrollLeft = Math.max(0, reachableLeft);
    // While the replaced result is still shown (dimmed), keep the restore pending for the live rows.
    if (!dimmed && reachableTop >= pendingPosition.top && reachableLeft >= pendingPosition.left) clearPendingGridScroll(scrollKey);
  }, [scrollKey, contentHeight, contentWidth, dimmed]);
  const cancelPendingScrollRestore = () => clearPendingGridScroll(scrollKey);
  const handleGridScroll = () => {
    const scrollElement = scrollRef.current;
    if (scrollElement) rememberGridScroll(scrollKey, { top: scrollElement.scrollTop, left: scrollElement.scrollLeft });
    onGridScroll();
  };

  const totalWidth = columnVirtualizer.getTotalSize();
  const virtualRows = rowVirtualizer.getVirtualItems();
  const virtualColumns = columnVirtualizer.getVirtualItems();
  const rectangle = selection?.rectangle;

  // ---------- editing ----------

  const firstEditableColumn = columnDefinitions.findIndex((_column, columnIndex) => isEditableColumn(editTarget, columnIndex));
  const previousNewRowCount = useRef(pending.newRows.length);
  useEffect(() => {
    if (pending.newRows.length > previousNewRowCount.current && columnCount > 0) {
      const newRowIndex = rowCount - 1;
      onSelectionChange(singleCellSelection({ rowIndex: newRowIndex, columnIndex: Math.max(0, firstEditableColumn) }));
      rowVirtualizer.scrollToIndex(newRowIndex);
      scrollRef.current?.focus();
    }
    previousNewRowCount.current = pending.newRows.length;
  }, [pending.newRows.length]);

  const startEditing = (rowIndex: number, columnIndex: number, typedCharacter?: string) => {
    if (!editTarget?.editable || resultTab.editBusy.peek() || editingCell) return;
    if (!isEditableColumn(editTarget, columnIndex)) {
      showEditHint(resultTab, `Column "${columnDefinitions[columnIndex]?.name}" is not editable (computed or from another table).`);
      return;
    }
    if (pending.deletedRows.has(rowIndex)) {
      showEditHint(resultTab, "This row is marked for deletion. Revert it to edit.");
      return;
    }
    const currentCell = effectiveCell(resultRows, pending, rowIndex, columnIndex);
    const baselineText = currentCell.isDefault ? "" : editorTextFor(currentCell.value);
    setEditingCell({ rowIndex, columnIndex, initialText: typedCharacter ?? baselineText, baselineText });
  };

  const commitEdit = (editedText: string, moveRight: boolean) => {
    if (!editingCell) return;
    const { rowIndex, columnIndex } = editingCell;
    setEditingCell(null);
    const isNewRow = rowIndex >= resultRows.length;
    if (isNewRow && editedText === "") {
      resultTab.pending.value = withDraftCellCleared(resultTab.pending.peek(), resultRows.length, rowIndex, columnIndex);
    } else {
      const originalValue = isNewRow ? undefined : resultRows[rowIndex][columnIndex];
      const editedValue = parseEditedText(editedText, columnTypeAt(columnDefinitions, columnIndex), originalValue);
      resultTab.pending.value = withCellValue(resultTab.pending.peek(), resultRows, rowIndex, columnIndex, editedValue);
    }
    scrollRef.current?.focus();
    if (moveRight) moveActiveCell(0, 1, false);
  };

  const cancelEdit = () => {
    setEditingCell(null);
    scrollRef.current?.focus();
  };

  // ---------- column resizing ----------

  const setColumnWidth = (columnIndex: number, newWidth: number) => {
    const nextWidths = resultTab.columnWidths.peek().slice();
    nextWidths[columnIndex] = Math.max(MIN_RESIZE_WIDTH, Math.round(newWidth));
    resultTab.columnWidths.value = nextWidths;
  };

  const startColumnResize = (pointerEvent: PointerEvent, columnIndex: number) => {
    pointerEvent.preventDefault();
    pointerEvent.stopPropagation();
    const startX = pointerEvent.clientX;
    const startWidth = resultTab.columnWidths.peek()[columnIndex] ?? FALLBACK_COLUMN_WIDTH;
    const handleMove = (moveEvent: PointerEvent) => {
      suppressHeaderClickRef.current = true;
      setColumnWidth(columnIndex, startWidth + moveEvent.clientX - startX);
    };
    const stopResize = () => {
      setTimeout(() => { suppressHeaderClickRef.current = false; }, 0);
      window.removeEventListener("pointermove", handleMove);
      window.removeEventListener("pointerup", stopResize);
      window.removeEventListener("pointercancel", stopResize);
    };
    window.addEventListener("pointermove", handleMove);
    window.addEventListener("pointerup", stopResize);
    window.addEventListener("pointercancel", stopResize);
  };

  const autoFitColumn = (columnIndex: number) => {
    if (!scrollRef.current) return;
    setColumnWidth(columnIndex, autoFitColumnWidth(
      columnDefinitions[columnIndex], columnIndex, resultTab.rows, createTextMeasurer(scrollRef.current), showTypes,
    ));
  };

  // ---------- selection ----------

  const copySelection = (includeHeader: boolean) => {
    if (!selection) return;
    void writeClipboardText(buildTsv(resultTab.rows, columnDefinitions, selection.rectangle, includeHeader));
  };

  const moveActiveCell = (rowDelta: number, columnDelta: number, extend: boolean) => {
    if (rowCount === 0 || columnCount === 0) return;
    const currentCell = selection?.activeCell ?? { rowIndex: 0, columnIndex: 0 };
    const nextCell: CellPosition = {
      rowIndex: Math.max(0, Math.min(rowCount - 1, currentCell.rowIndex + rowDelta)),
      columnIndex: Math.max(0, Math.min(columnCount - 1, currentCell.columnIndex + columnDelta)),
    };
    onSelectionChange(extend && selection ? extendedSelection(selection, nextCell) : singleCellSelection(nextCell));
    rowVirtualizer.scrollToIndex(nextCell.rowIndex);
    columnVirtualizer.scrollToIndex(nextCell.columnIndex);
  };

  const handleKeyDown = (keyboardEvent: KeyboardEvent) => {
    const hasModifier = keyboardEvent.metaKey || keyboardEvent.ctrlKey;
    const pressedKey = keyboardEvent.key.toLowerCase();
    if (hasModifier && pressedKey === "c") {
      keyboardEvent.preventDefault();
      copySelection(keyboardEvent.shiftKey);
      return;
    }
    if (hasModifier && pressedKey === "a") {
      keyboardEvent.preventDefault();
      if (rowCount > 0 && columnCount > 0) onSelectionChange(selectAllSelection(rowCount, columnCount));
      return;
    }
    if (hasModifier && pressedKey === "backspace") {
      keyboardEvent.preventDefault();
      if (editTarget?.editable && selection) setSelectionToNull(resultTab, selection.rectangle);
      return;
    }
    if (selection && !hasModifier && !keyboardEvent.altKey && editTarget?.editable) {
      const { rowIndex, columnIndex } = selection.activeCell;
      if (pressedKey === "enter" || pressedKey === "f2") {
        keyboardEvent.preventDefault();
        startEditing(rowIndex, columnIndex);
        return;
      }
      if (keyboardEvent.key.length === 1) {
        keyboardEvent.preventDefault();
        startEditing(rowIndex, columnIndex, keyboardEvent.key);
        return;
      }
    }
    const arrowDeltas: Record<string, [number, number]> = {
      arrowup: [-1, 0], arrowdown: [1, 0], arrowleft: [0, -1], arrowright: [0, 1],
    };
    const delta = arrowDeltas[pressedKey];
    if (delta) {
      keyboardEvent.preventDefault();
      moveActiveCell(delta[0], delta[1], keyboardEvent.shiftKey);
    }
  };

  /** Pointer position → body cell (clamped), using viewport coordinates against the scroll container. */
  const locateBodyPointer = (clientX: number, clientY: number): { rowIndex: number; columnIndex: number } | null => {
    const scrollElement = scrollRef.current;
    if (!scrollElement || rowCount === 0 || columnCount === 0) return null;
    const bounds = scrollElement.getBoundingClientRect();
    const contentY = clientY - bounds.top + scrollElement.scrollTop - HEADER_HEIGHT;
    const contentX = clientX - bounds.left + scrollElement.scrollLeft;
    return {
      rowIndex: Math.max(0, Math.min(rowCount - 1, Math.floor(contentY / ROW_HEIGHT))),
      columnIndex: columnAtContentX(contentX, resultTab.columnWidths.peek(), columnCount),
    };
  };

  const startBodyDrag = (mouseEvent: MouseEvent, dragMode: DragMode, startSelection: GridSelection | null) => {
    const scrollElement = scrollRef.current;
    if (!scrollElement) return;
    const anchorRow = (mouseEvent.shiftKey ? startSelection?.anchorCell.rowIndex : undefined);
    let lastPointer = { clientX: mouseEvent.clientX, clientY: mouseEvent.clientY };
    let lastKey = "";
    const applyPointer = () => {
      const hitCell = locateBodyPointer(lastPointer.clientX, lastPointer.clientY);
      if (!hitCell) return;
      const hitKey = `${hitCell.rowIndex}:${hitCell.columnIndex}`;
      if (hitKey === lastKey) return;
      lastKey = hitKey;
      if (dragMode === "rows") {
        onSelectionChange(rowSelection(anchorRow ?? initialRow, hitCell.rowIndex, columnCount));
      } else {
        onSelectionChange(extendedSelection(dragAnchorSelection, hitCell));
      }
    };
    const initialHit = locateBodyPointer(mouseEvent.clientX, mouseEvent.clientY);
    if (!initialHit) return;
    const initialRow = initialHit.rowIndex;
    const dragAnchorSelection = mouseEvent.shiftKey && startSelection ? startSelection : singleCellSelection(initialHit);
    applyPointer();

    const autoScrollTimer = setInterval(() => {
      const bounds = scrollElement.getBoundingClientRect();
      const overshootX = lastPointer.clientX < bounds.left + ROW_NUMBER_WIDTH
        ? lastPointer.clientX - (bounds.left + ROW_NUMBER_WIDTH)
        : Math.max(0, lastPointer.clientX - (bounds.left + scrollElement.clientWidth));
      const overshootY = lastPointer.clientY < bounds.top + HEADER_HEIGHT
        ? lastPointer.clientY - (bounds.top + HEADER_HEIGHT)
        : Math.max(0, lastPointer.clientY - (bounds.top + scrollElement.clientHeight));
      if (overshootX === 0 && overshootY === 0) return;
      const clampStep = (overshoot: number) => Math.max(-AUTOSCROLL_MAX_STEP, Math.min(AUTOSCROLL_MAX_STEP, overshoot));
      // dragging cells left of the gutter must not scroll rows-mode drags horizontally
      scrollElement.scrollBy(dragMode === "rows" ? 0 : clampStep(overshootX), clampStep(overshootY));
      applyPointer();
    }, AUTOSCROLL_INTERVAL_MS);

    const handleMove = (moveEvent: MouseEvent) => {
      lastPointer = { clientX: moveEvent.clientX, clientY: moveEvent.clientY };
      applyPointer();
    };
    const stopDrag = () => {
      clearInterval(autoScrollTimer);
      window.removeEventListener("mousemove", handleMove);
      window.removeEventListener("mouseup", stopDrag);
    };
    window.addEventListener("mousemove", handleMove);
    window.addEventListener("mouseup", stopDrag);
  };

  const handleBodyMouseDown = (mouseEvent: MouseEvent) => {
    const scrollElement = scrollRef.current;
    if (!scrollElement || mouseEvent.button !== 0) return;
    const bounds = scrollElement.getBoundingClientRect();
    const localX = mouseEvent.clientX - bounds.left;
    const localY = mouseEvent.clientY - bounds.top;
    // scrollbars and the sticky header have their own handling
    if (localX > scrollElement.clientWidth || localY > scrollElement.clientHeight || localY < HEADER_HEIGHT) return;
    if ((mouseEvent.metaKey || mouseEvent.ctrlKey) && foreignKeyNavigation && localX >= ROW_NUMBER_WIDTH) {
      const hitCell = locateBodyPointer(mouseEvent.clientX, mouseEvent.clientY);
      if (hitCell && foreignKeyNavigation.linkStateOf(hitCell.rowIndex, hitCell.columnIndex)?.ok) {
        mouseEvent.preventDefault();
        foreignKeyNavigation.follow(hitCell.rowIndex, hitCell.columnIndex);
        return;
      }
    }
    mouseEvent.preventDefault(); // no native text selection while dragging
    scrollElement.focus();
    startBodyDrag(mouseEvent, localX < ROW_NUMBER_WIDTH ? "rows" : "cells", selection);
  };

  const handleDoubleClick = (mouseEvent: MouseEvent) => {
    const scrollElement = scrollRef.current;
    if (!scrollElement || !editTarget?.editable) return;
    const bounds = scrollElement.getBoundingClientRect();
    const localX = mouseEvent.clientX - bounds.left;
    const localY = mouseEvent.clientY - bounds.top;
    if (localX < ROW_NUMBER_WIDTH || localY < HEADER_HEIGHT || localX > scrollElement.clientWidth || localY > scrollElement.clientHeight) return;
    const hitCell = locateBodyPointer(mouseEvent.clientX, mouseEvent.clientY);
    if (hitCell) startEditing(hitCell.rowIndex, hitCell.columnIndex);
  };

  const handleContextMenu = (mouseEvent: MouseEvent) => {
    const scrollElement = scrollRef.current;
    if (!scrollElement) return;
    const bounds = scrollElement.getBoundingClientRect();
    const localX = mouseEvent.clientX - bounds.left;
    const localY = mouseEvent.clientY - bounds.top;
    if (localX < ROW_NUMBER_WIDTH || localY < HEADER_HEIGHT || localX > scrollElement.clientWidth || localY > scrollElement.clientHeight) return;
    const hitCell = locateBodyPointer(mouseEvent.clientX, mouseEvent.clientY);
    if (!hitCell || hitCell.rowIndex >= resultRows.length) return;
    const rectangleContainsCell = rectangle !== undefined
      && hitCell.rowIndex >= rectangle.firstRow && hitCell.rowIndex <= rectangle.lastRow
      && hitCell.columnIndex >= rectangle.firstColumn && hitCell.columnIndex <= rectangle.lastColumn;
    const menuRectangle = rectangleContainsCell && rectangle ? rectangle : singleCellSelection(hitCell).rectangle;
    const keyItems = foreignKeyNavigation?.menuItemsFor(hitCell.rowIndex, hitCell.columnIndex) ?? [];
    const extraItems = selectionMenuItems?.(menuRectangle) ?? [];
    const menuItems = [...keyItems, ...extraItems.map((item, index) => (index === 0 && keyItems.length > 0 ? { ...item, separatorBefore: true } : item))];
    if (menuItems.length === 0) return;
    if (!rectangleContainsCell) onSelectionChange(singleCellSelection(hitCell));
    scrollElement.focus();
    showContextMenu(mouseEvent, menuItems);
  };

  const handleHeaderClick = (mouseEvent: MouseEvent, columnIndex: number) => {
    scrollRef.current?.focus();
    if (suppressHeaderClickRef.current) return;
    if (mouseEvent.metaKey || mouseEvent.ctrlKey) {
      const anchorColumn = mouseEvent.shiftKey && selection ? selection.anchorCell.columnIndex : columnIndex;
      onSelectionChange(columnSelection(anchorColumn, columnIndex, rowCount));
      return;
    }
    onHeaderSort(columnIndex, mouseEvent.shiftKey);
  };

  const sortKeys = resultTab.sort;
  // a column referenced by name must be unambiguous; duplicates can only be filtered through the WHERE bar
  const nameCounts = new Map<string, number>();
  for (const columnDefinition of columnDefinitions) nameCounts.set(columnDefinition.name, (nameCounts.get(columnDefinition.name) ?? 0) + 1);

  return (
    <div
      ref={scrollRef}
      class={`relative h-full w-full select-none overflow-auto bg-grid-bg font-mono text-[13px] text-grid-text outline-none transition-opacity ${dimmed ? "opacity-50" : ""}`}
      aria-busy={dimmed}
      tabIndex={0}
      onKeyDown={handleKeyDown}
      onMouseDown={handleBodyMouseDown}
      onDblClick={handleDoubleClick}
      onContextMenu={handleContextMenu}
      onScroll={handleGridScroll}
      onWheel={cancelPendingScrollRestore}
    >
      <div style={{ width: totalWidth, height: rowVirtualizer.getTotalSize() + HEADER_HEIGHT + bottomClearance, position: "relative" }}>
        {/* header */}
        <div
          class="sticky top-0 z-20 border-b border-grid-line bg-grid-header"
          style={{ height: HEADER_HEIGHT, width: totalWidth }}
        >
          <div
            class="sticky left-0 z-30 cursor-pointer border-r border-grid-line bg-grid-header"
            style={{ width: ROW_NUMBER_WIDTH, height: HEADER_HEIGHT }}
            title="Select all"
            onMouseDown={(mouseEvent) => {
              mouseEvent.preventDefault();
              scrollRef.current?.focus();
              if (rowCount > 0 && columnCount > 0) onSelectionChange(selectAllSelection(rowCount, columnCount));
            }}
          />
          {virtualColumns.map((virtualColumn) => {
            const columnDefinition = columnDefinitions[virtualColumn.index];
            const sortPosition = sortKeys.findIndex((sortKey) => sortKey.columnIndex === virtualColumn.index);
            const sortKey = sortPosition >= 0 ? sortKeys[sortPosition] : undefined;
            const isColumnSelected = rectangle !== undefined
              && virtualColumn.index >= rectangle.firstColumn && virtualColumn.index <= rectangle.lastColumn
              && rectangle.firstRow === 0 && rectangle.lastRow === rowCount - 1;
            const hasColumnFilter = columnHasFilterTerm?.(virtualColumn.index) ?? false;
            const isDuplicateName = (nameCounts.get(columnDefinition.name) ?? 0) > 1;
            const isFilterOpen = filterPopoverColumnIndex === virtualColumn.index;
            const columnKind = columnKindOf(editTarget, virtualColumn.index, outgoingKeyCountOf?.(virtualColumn.index) ?? 0);
            const KindIcon = columnKind === "primary" ? Key : columnKind === "foreign" ? Link : Columns3;
            const kindLabel = COLUMN_KIND_LABEL[columnKind];
            return (
              <div
                key={virtualColumn.key}
                data-header-cell={virtualColumn.index}
                data-column-kind={columnKind}
                class={`group/header absolute top-0 cursor-pointer overflow-hidden border-r border-grid-line px-2 hover:bg-bg-3 ${
                  isColumnSelected ? "bg-grid-selection" : ""
                }`}
                style={{ left: virtualColumn.start, width: virtualColumn.size, height: HEADER_HEIGHT }}
                title={`${columnDefinition.name} (${columnDefinition.type})${kindLabel ? ` · ${kindLabel}` : ""}`}
                onClick={(mouseEvent) => handleHeaderClick(mouseEvent, virtualColumn.index)}
              >
                <div class="flex items-center gap-1 font-sans text-[12px] font-medium text-grid-text" style={{ height: HEADER_HEIGHT - 1 }}>
                  <KindIcon size={12} class={`shrink-0 ${COLUMN_KIND_ICON_CLASS[columnKind]}`} data-testid="column-kind-icon" />
                  <span class="min-w-0 truncate">{columnDefinition.name}</span>
                  {showTypes && <span class="min-w-0 shrink-[3] truncate text-[11px] text-grid-muted">{columnDefinition.type}</span>}
                  {!plainHeaders && <button
                    class={`btn !p-0.5 shrink-0 ${
                      hasColumnFilter || isFilterOpen ? "text-link opacity-100"
                        : "text-grid-muted opacity-60 hover:!opacity-100"
                    } ${isDuplicateName ? "cursor-not-allowed" : ""}`}
                    data-testid="column-filter-funnel"
                    data-active={hasColumnFilter ? "true" : undefined}
                    title={isDuplicateName ? "duplicate column name — use the WHERE bar"
                      : hasColumnFilter ? `Edit filter on ${columnDefinition.name}` : `Filter ${columnDefinition.name}`}
                    disabled={isDuplicateName || filtersDisabled}
                    onMouseDown={(mouseEvent) => mouseEvent.stopPropagation()}
                    onPointerDown={(pointerEvent) => pointerEvent.stopPropagation()}
                    onClick={(mouseEvent) => {
                      mouseEvent.stopPropagation();
                      const headerCell = mouseEvent.currentTarget.closest("[data-header-cell]");
                      if (headerCell) onToggleColumnFilter(virtualColumn.index, headerCell.getBoundingClientRect());
                    }}
                  >
                    <Funnel size={11} fill={hasColumnFilter ? "currentColor" : "none"} />
                  </button>}
                  <span class="flex-1" />
                  {sortKey ? (
                    <span class="shrink-0 pr-1 text-[10px] text-grid-text" data-testid="sort-indicator">
                      {sortKey.direction === "asc" ? "▲" : "▼"}{sortKeys.length > 1 ? sortPosition + 1 : ""}
                    </span>
                  ) : !plainHeaders && (
                    <ChevronsUpDown size={11} class="shrink-0 text-grid-muted opacity-60" data-testid="sort-affordance" />
                  )}
                </div>
                <div
                  class="absolute right-0 top-0 z-10 h-full w-[6px] cursor-col-resize hover:bg-accent/60"
                  data-testid="resize-handle"
                  onPointerDown={(pointerEvent) => startColumnResize(pointerEvent, virtualColumn.index)}
                  onClick={(clickEvent) => clickEvent.stopPropagation()}
                  onDblClick={(doubleClickEvent) => {
                    doubleClickEvent.stopPropagation();
                    autoFitColumn(virtualColumn.index);
                  }}
                />
              </div>
            );
          })}
        </div>
        {/* rows */}
        {virtualRows.map((virtualRow) => {
          const isNewRow = virtualRow.index >= resultRows.length;
          const isDeletedRow = pending.deletedRows.has(virtualRow.index);
          const rowHasChange = rowHasPendingChange(pending, resultRows.length, virtualRow.index);
          const rowInSelection = rectangle !== undefined
            && virtualRow.index >= rectangle.firstRow && virtualRow.index <= rectangle.lastRow;
          return (
            <div
              key={virtualRow.key}
              class={`group absolute left-0 hover:bg-fg/[0.04] ${
                isNewRow ? "bg-grid-inserted" : isDeletedRow ? "bg-grid-deleted text-grid-deletedText line-through" : ""
              }`}
              data-row={virtualRow.index}
              style={{ top: HEADER_HEIGHT + virtualRow.start, height: ROW_HEIGHT, width: totalWidth }}
            >
              <div
                class={`sticky left-0 z-10 cursor-pointer overflow-hidden border-b border-r border-grid-lineRow border-r-grid-line pr-1 text-right font-mono text-[11px] ${
                  rowInSelection ? "bg-grid-gutterSelected text-fg"
                    : isNewRow ? "bg-grid-inserted text-grid-gutterText" : "bg-grid-gutter text-grid-gutterText"
                }`}
                style={{ width: ROW_NUMBER_WIDTH, height: ROW_HEIGHT, lineHeight: `${ROW_HEIGHT - 1}px` }}
              >
                {isNewRow ? <span class="text-success" data-testid="inserted-marker">+</span> : virtualRow.index + 1}
                {rowHasChange && (
                  <button
                    class="absolute left-0.5 top-[3px] flex h-4 w-4 items-center justify-center rounded bg-bg-3 text-fg opacity-0 hover:bg-accent group-hover:opacity-100"
                    data-testid="revert-row"
                    title="Revert this row"
                    onMouseDown={(mouseEvent) => mouseEvent.stopPropagation()}
                    onClick={() => {
                      resultTab.pending.value = withRowReverted(resultTab.pending.peek(), resultRows.length, virtualRow.index);
                    }}
                  >
                    <Undo2 size={11} />
                  </button>
                )}
              </div>
              {virtualColumns.map((virtualColumn) => {
                const cellState = effectiveCell(resultRows, pending, virtualRow.index, virtualColumn.index);
                const cellValue = cellState.value;
                const isEditedCell = cellState.state === "edited" && !isDeletedRow;
                const isEditingThisCell = editingCell?.rowIndex === virtualRow.index
                  && editingCell.columnIndex === virtualColumn.index;
                const columnType = columnDefinitions[virtualColumn.index].type;
                const isSelected = rowInSelection && rectangle !== undefined
                  && virtualColumn.index >= rectangle.firstColumn && virtualColumn.index <= rectangle.lastColumn;
                const formattedCell = formatCell(cellValue, columnType);
                const alignRight = formattedCell.kind === "number";
                const linkState = !isNewRow && !isEditingThisCell && cellValue !== null
                  ? foreignKeyNavigation?.linkStateOf(virtualRow.index, virtualColumn.index) : undefined;
                return (
                  <div
                    key={virtualColumn.key}
                    data-cell={`${virtualRow.index}:${virtualColumn.index}`}
                    data-edit-state={isDeletedRow ? "deleted" : cellState.state}
                    class={`group/cell absolute top-0 truncate border-b border-r border-grid-lineRow border-r-grid-line px-2 ${
                      alignRight ? "text-right" : ""
                    } ${cellState.isDefault ? "italic text-grid-null" : CELL_KIND_CLASS[formattedCell.kind]} ${
                      isSelected ? "bg-grid-selection" : isEditedCell ? "bg-grid-updated" : ""
                    } ${isDeletedRow ? "!text-grid-deletedText line-through" : ""}`}
                    style={{
                      left: virtualColumn.start, width: virtualColumn.size,
                      height: ROW_HEIGHT, lineHeight: `${ROW_HEIGHT - 1}px`,
                    }}
                  >
                    {isEditingThisCell && editingCell ? (
                      <CellEditor
                        initialText={editingCell.initialText}
                        baselineText={editingCell.baselineText}
                        alignRight={alignRight}
                        onCommit={commitEdit}
                        onCancel={cancelEdit}
                      />
                    ) : cellState.isDefault ? "DEFAULT" : formattedCell.text}
                    {linkState && (
                      <button
                        class={`absolute right-0 top-0 hidden h-full w-5 items-center justify-center bg-grid-header group-hover/cell:flex ${
                          linkState.ok ? "text-link hover:bg-selection" : "cursor-not-allowed text-fg-muted opacity-70"
                        }`}
                        data-testid="fk-arrow"
                        disabled={!linkState.ok}
                        title={linkState.ok ? `Go to referenced row (${linkClickLabel})` : linkState.reason}
                        onMouseDown={(mouseEvent) => mouseEvent.stopPropagation()}
                        onDblClick={(doubleClickEvent) => doubleClickEvent.stopPropagation()}
                        onClick={(mouseEvent) => {
                          mouseEvent.stopPropagation();
                          foreignKeyNavigation?.follow(virtualRow.index, virtualColumn.index);
                        }}
                      >
                        <ArrowUpRight size={12} />
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          );
        })}
      </div>
    </div>
  );
}
