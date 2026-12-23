import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";
import { AlertTriangle, Pin, PinOff, X } from "lucide-preact";
import { applySortAndFilter, dialectOf, runTableTab } from "../state/runner";
import { planTextOf } from "../state/explainModel";
import { foreignKeysFor } from "../state/foreignKeys";
import { followForeignKey } from "../state/foreignKeyNav";
import { describeIncomingForeignKey, incomingJump, outgoingJump, outgoingKeysOfColumn } from "./foreignKeys";
import { nextOrderByText } from "./orderBy";
import { gridMenuItemsFor } from "../state/exportData";
import { TableBars } from "./TableBars";
import { TableToolbar } from "./TableToolbar";
import { showContextMenu, type ContextMenuItem } from "./explorer/ContextMenu";
import { ResultQueryDialog } from "./ResultQueryDialog";
import { resultTitle } from "./resultStatus";
import { confirmDiscardPending } from "../state/edits";
import { RUN_REPORT_VIEW, runtimeFor, type EditorTab, type ResultTab } from "../state/store";
import { finishedCount, reportTotals, type RunReport } from "../state/runReport";
import { RunReportView } from "./RunReportView";
import { ResultToolbar } from "./EditToolbar";
import { RowCountPill } from "./RowCountPill";
import { sumLabel, sumOfSelection } from "./selectionSum";
import { PendingChangesBar } from "./PendingChangesBar";
import { FilterBar } from "./FilterBar";
import { ColumnFilterPopover } from "./ColumnFilterPopover";
import { Grid, type GridForeignKeyNavigation, type GridSelection } from "./Grid";
import { selectedColumnCount, selectedRowCount } from "./gridSelection";
import { nextSortKeys } from "./sqlWrap";
import { hasColumnTerm, splitWhereTerms } from "./whereTerms";
import { modifierLabel } from "../platform";
import { ValueViewer } from "./ValueViewer";

const SESSION_RESET_MESSAGE =
  "Session reset: the connection dropped. Any open transaction was rolled back; SET values and temporary tables are gone.";

function readOnlyLabel(reason: string | undefined): string {
  if (!reason) return "read-only";
  return /^read-only/i.test(reason) ? reason : `read-only: ${reason}`;
}

export function ResultsPanel({ editorTab }: { editorTab: EditorTab }) {
  const tabRuntime = runtimeFor(editorTab.id);
  const resultTabs = tabRuntime.resultTabs.value;
  const report = tabRuntime.runReportHidden.value ? null : tabRuntime.runReport.value;
  const pickedResult = resultTabs.find((resultTab) => resultTab.id === tabRuntime.activeResultId.value);
  // the report is shown when picked, and when the picked result is gone
  const isReportShown = report !== null && pickedResult === undefined;
  const activeResult = isReportShown ? undefined : pickedResult ?? resultTabs[0];
  // a new run adds a tab at the end of the strip: bring the active one into view (only when it changes)
  const resultStripRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    resultStripRef.current?.querySelector('[data-result-active="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [activeResult?.id, resultTabs.length, isReportShown]);

  if (resultTabs.length === 0 && report === null) {
    return <div class="flex h-full flex-col items-center justify-center gap-2 text-fg-muted">
      <span>Results land here.</span>
      <span class="flex items-center gap-2 text-[12px]"><kbd class="rounded border border-control bg-field px-1.5 py-0.5 font-sans text-[11px] text-fg">{modifierLabel}Enter</kbd> runs the statement at the cursor</span>
    </div>;
  }
  return (
    <div class="flex h-full flex-col">
      <div
        ref={resultStripRef}
        class="tab-strip flex h-9 shrink-0 items-center gap-1 overflow-x-auto bg-panel px-1.5"
        onWheel={(wheelEvent) => { if (wheelEvent.deltaX === 0) wheelEvent.currentTarget.scrollLeft += wheelEvent.deltaY; }}
      >
        {report && <RunReportStripEntry editorTab={editorTab} report={report} isActive={isReportShown} />}
        {resultTabs.map((resultTab, index) => {
          return (
            <ResultStripEntry
              key={resultTab.id} editorTab={editorTab} resultTab={resultTab} index={index}
              isActive={resultTab.id === activeResult?.id}
            />
          );
        })}
      </div>
      {isReportShown && <RunReportView key={report.batchId} editorTab={editorTab} report={report} />}
      {activeResult && <ResultView key={activeResult.id} editorTab={editorTab} resultTab={activeResult} />}
    </div>
  );
}

/** One result in the strip: double-click renames it; the right-click menu has every action. */
function ResultStripEntry({ editorTab, resultTab, index, isActive }: {
  editorTab: EditorTab; resultTab: ResultTab; index: number; isActive: boolean;
}) {
  const tabRuntime = runtimeFor(editorTab.id);
  const [titleDraft, setTitleDraft] = useState<string | null>(null); // null = not renaming
  const [isQueryShown, setQueryShown] = useState(false);
  const state = resultTab.state.value;
  const isPinned = resultTab.pinned.value;
  const title = resultTitle(resultTab.customTitle.value, resultTab.originalSql, index);
  const hasQuery = resultTab.sql !== ""; // an error raised before anything ran has none

  const activate = () => { tabRuntime.userPickedView = true; tabRuntime.activeResultId.value = resultTab.id; };
  const togglePin = () => { resultTab.pinned.value = !resultTab.pinned.peek(); };
  const startRename = () => setTitleDraft(resultTab.customTitle.peek() || title);
  const commitRename = (draft: string) => {
    // the automatic title left as it was (or an emptied field) means no custom name
    const newTitle = draft.trim();
    resultTab.customTitle.value = newTitle === resultTitle("", resultTab.originalSql, index) ? "" : newTitle;
    setTitleDraft(null);
  };
  const close = async () => {
    if (!(await confirmDiscardPending([resultTab]))) return;
    tabRuntime.resultTabs.value = tabRuntime.resultTabs.value.filter((existing) => existing.id !== resultTab.id);
  };

  return (
    <div
      class={`tab-pill flex h-[26px] max-w-[240px] shrink-0 cursor-pointer items-center gap-1.5 px-2 ${
        isActive ? "" : "text-fg-muted hover:bg-bg-3"
      }`}
      data-testid="result-tab" data-result-active={isActive ? "true" : undefined}
      onClick={activate}
      onContextMenu={(mouseEvent) => showContextMenu(mouseEvent, [
        { label: "View query", disabled: !hasQuery, onSelect: () => setQueryShown(true) },
        { label: "Copy query", disabled: !hasQuery, onSelect: () => { void navigator.clipboard.writeText(resultTab.sql); } },
        { label: "Rename…", separatorBefore: true, onSelect: startRename },
        { label: isPinned ? "Unpin" : "Pin", title: "A pinned result is never dropped when old results are trimmed", onSelect: togglePin },
        { label: "Close result", separatorBefore: true, onSelect: () => { void close(); } },
      ])}
    >
      <span class={`h-1.5 w-1.5 shrink-0 rounded-full ${
        state === "running" ? "animate-pulse bg-warning" : state === "done" ? "bg-success" : "bg-danger"
      }`} />
      {titleDraft !== null ? (
        <input
          ref={(inputElement) => { if (inputElement && document.activeElement !== inputElement) { inputElement.focus(); inputElement.select(); } }}
          data-testid="result-rename-input" aria-label="Result name" spellcheck={false}
          class="w-36 rounded border border-control bg-field px-1 font-mono text-[11px] text-fg" value={titleDraft}
          onClick={(clickEvent) => clickEvent.stopPropagation()}
          onInput={(inputEvent) => setTitleDraft(inputEvent.currentTarget.value)}
          onBlur={() => setTitleDraft(null)}
          onKeyDown={(keyboardEvent) => {
            keyboardEvent.stopPropagation();
            if (keyboardEvent.key === "Escape") setTitleDraft(null);
            if (keyboardEvent.key === "Enter") commitRename(keyboardEvent.currentTarget.value);
          }}
        />
      ) : (
        <span class="truncate font-mono text-[11px]" data-testid="result-title" title="Double-click to rename" onDblClick={startRename}>{title}</span>
      )}
      <button
        class={`btn !p-0.5 ${isPinned ? "text-link" : "opacity-50"}`}
        title={isPinned ? "Unpin" : "Pin (never dropped when old results are trimmed)"}
        onClick={(clickEvent) => { clickEvent.stopPropagation(); togglePin(); }}
      >
        {isPinned ? <PinOff size={11} /> : <Pin size={11} />}
      </button>
      <button class="btn !p-0.5 opacity-50 hover:opacity-100" title="Close result" onClick={(clickEvent) => { clickEvent.stopPropagation(); void close(); }}>
        <X size={11} />
      </button>
      {isQueryShown && (
        // rendered inside the tab: its clicks, right-clicks and scrolling must not reach the tab or the strip
        <div
          class="cursor-default text-fg" onClick={(clickEvent) => clickEvent.stopPropagation()}
          onContextMenu={(mouseEvent) => mouseEvent.stopPropagation()} onWheel={(wheelEvent) => wheelEvent.stopPropagation()}
        >
          <ResultQueryDialog
            resultTab={resultTab} title={resultTab.customTitle.value || "Executed query"}
            profileKind={dialectOf(editorTab)} onClose={() => setQueryShown(false)}
          />
        </div>
      )}
    </div>
  );
}

/** The first entry of the result strip while a batch report is kept. */
function RunReportStripEntry({ editorTab, report, isActive }: { editorTab: EditorTab; report: RunReport; isActive: boolean }) {
  const tabRuntime = runtimeFor(editorTab.id);
  const totals = reportTotals(report.entries);
  const needsAttention = tabRuntime.runReportAttention.value && !isActive;
  return (
    <div
      class={`tab-pill flex h-[26px] shrink-0 cursor-pointer items-center gap-1.5 px-2 ${
        isActive ? "" : needsAttention ? "bg-warning/20" : "text-fg-muted hover:bg-bg-3"
      }`}
      data-testid="run-report-tab" data-result-active={isActive ? "true" : undefined}
      data-attention={needsAttention ? "true" : undefined}
      onClick={() => {
        tabRuntime.userPickedView = true;
        tabRuntime.runReportAttention.value = false;
        tabRuntime.activeResultId.value = RUN_REPORT_VIEW;
      }}
    >
      <span class={`h-1.5 w-1.5 rounded-full ${
        !report.finished ? "animate-pulse bg-warning" : totals.succeeded === totals.total ? "bg-success" : "bg-danger"
      }`} />
      <span class="font-mono text-[11px]">Run {finishedCount(totals)}/{totals.total}</span>
      {totals.failed > 0 && <span class="text-[11px] text-danger">{totals.failed} failed</span>}
      <button
        class="btn !p-0.5 opacity-50 hover:opacity-100" title="Close run report" data-testid="run-report-close"
        onClick={(clickEvent) => {
          clickEvent.stopPropagation();
          tabRuntime.runReportHidden.value = true;
          if (isActive) tabRuntime.activeResultId.value = tabRuntime.resultTabs.value.at(-1)?.id ?? null;
        }}
      >
        <X size={11} />
      </button>
    </div>
  );
}

/**
 * Builds the grid's foreign-key navigation from the result's column provenance and the loaded keys; undefined
 * when no column has an outgoing key and no source table has incoming ones (nothing to show).
 */
function foreignKeyNavigationFor(editorTab: EditorTab, resultTab: ResultTab): GridForeignKeyNavigation | undefined {
  const columns = resultTab.columns.value;
  const database = editorTab.database;
  const keysOfColumn = (columnIndex: number) => outgoingKeysOfColumn(
    foreignKeysFor(editorTab.profileId, database, columns[columnIndex]?.sourceTableOid), columns[columnIndex],
  );
  const hasAnyKeys = columns.some((_column, columnIndex) => keysOfColumn(columnIndex).length > 0
    || (foreignKeysFor(editorTab.profileId, database, columns[columnIndex].sourceTableOid)?.incoming.length ?? 0) > 0);
  if (!hasAnyKeys) return undefined;

  const outgoingResults = (rowIndex: number, columnIndex: number) => {
    const tableOid = columns[columnIndex]?.sourceTableOid;
    const row = resultTab.rows[rowIndex];
    if (tableOid === undefined || !row) return [];
    return keysOfColumn(columnIndex).map((foreignKey) => ({ foreignKey, result: outgoingJump(foreignKey, columns, row, tableOid) }));
  };
  const linkStateOf: GridForeignKeyNavigation["linkStateOf"] = (rowIndex, columnIndex) => {
    if (resultTab.rows[rowIndex]?.[columnIndex] === null) return undefined;
    const outgoing = outgoingResults(rowIndex, columnIndex);
    if (outgoing.length === 0) return undefined;
    const followable = outgoing.find((candidate) => candidate.result.ok);
    if (followable) return { ok: true };
    const firstFailure = outgoing[0].result;
    return { ok: false, reason: firstFailure.ok ? "" : firstFailure.reason };
  };
  return {
    linkStateOf,
    follow: (rowIndex, columnIndex) => {
      const followable = outgoingResults(rowIndex, columnIndex).find((candidate) => candidate.result.ok);
      if (followable?.result.ok) followForeignKey(editorTab, followable.result.jump);
    },
    menuItemsFor: (rowIndex, columnIndex) => {
      const items: ContextMenuItem[] = [];
      const outgoing = outgoingResults(rowIndex, columnIndex);
      const cellIsNull = resultTab.rows[rowIndex]?.[columnIndex] === null;
      for (const { foreignKey, result } of outgoing) {
        items.push({
          label: outgoing.length === 1 ? "Go to referenced row" : `Go to referenced row → ${foreignKey.target.schema}.${foreignKey.target.table}`,
          disabled: cellIsNull || !result.ok,
          title: cellIsNull ? "This cell is NULL." : result.ok ? undefined : result.reason,
          onSelect: () => { if (result.ok) followForeignKey(editorTab, result.jump); },
        });
      }
      const tableOid = columns[columnIndex]?.sourceTableOid;
      const row = resultTab.rows[rowIndex];
      const incomingKeys = foreignKeysFor(editorTab.profileId, database, tableOid)?.incoming ?? [];
      incomingKeys.forEach((foreignKey, keyPosition) => {
        const result = tableOid !== undefined && row ? incomingJump(foreignKey, columns, row, tableOid) : undefined;
        items.push({
          label: `Rows referencing this → ${describeIncomingForeignKey(foreignKey)}`,
          separatorBefore: keyPosition === 0 && items.length > 0,
          disabled: !result?.ok,
          title: result && !result.ok ? result.reason : undefined,
          onSelect: () => { if (result?.ok) followForeignKey(editorTab, result.jump); },
        });
      });
      return items;
    },
  };
}

export function ResultView({ editorTab, resultTab, tableMode = false }: { editorTab: EditorTab; resultTab: ResultTab; tableMode?: boolean }) {
  const [selection, setSelection] = useState<GridSelection | null>(null);
  const [viewerWidth, setViewerWidth] = useState(300);
  const [filterPopover, setFilterPopover] = useState<{ columnIndex: number; anchorRect: DOMRect } | null>(null);
  const closeFilterPopover = useCallback(() => setFilterPopover(null), []);
  const state = resultTab.state.value;
  const summary = resultTab.summary.value;
  const errorEvent = resultTab.error.value;
  const columns = resultTab.columns.value;
  const isRunning = state === "running";
  const editTarget = resultTab.editTarget.value;
  const isEditable = editTarget?.editable === true;
  // While a re-query (sort, WHERE, filters, reload) has no rows yet, keep the replaced result on screen, dimmed.
  const rowCountSoFar = resultTab.rowCount.value;
  const previousResult = isRunning && rowCountSoFar === 0 ? resultTab.previous : null;
  const showingPrevious = previousResult !== null && previousResult.columns.value.length > 0;
  const gridTab = showingPrevious && previousResult ? previousResult : resultTab;
  const hasGrid = showingPrevious || (columns.length > 0 && (summary?.hasResultSet ?? true));
  // an EXPLAIN result reads better as the plan's own text than as one narrow grid column
  const planText = !tableMode && !showingPrevious && hasGrid ? planTextOf(resultTab.originalSql, columns, resultTab.rows) : null;
  const elapsedText = `${Math.round(resultTab.elapsedMs.value)} ms`;

  useEffect(() => setSelection(null), [columns]);

  const activeCell = selection?.activeCell ?? null;
  const selectedValue = activeCell ? resultTab.rows[activeCell.rowIndex]?.[activeCell.columnIndex] ?? null : null;
  const hasSortOrFilter = resultTab.sort.length > 0 || resultTab.filter !== "";
  const showFilterBar = !tableMode && planText === null && resultTab.originalSql !== "" && (hasGrid || hasSortOrFilter);
  const foreignKeyNavigation = foreignKeyNavigationFor(editorTab, resultTab);
  // the funnel of a column is lit while the WHERE text has a top-level term about it
  const gridWhereTerms = useMemo(() => splitWhereTerms(gridTab.filter, dialectOf(editorTab)), [gridTab.filter, editorTab.profileId]);
  const handleHeaderSort = (columnIndex: number, additive: boolean) => {
    if (isRunning) return;
    if (tableMode && editorTab.table) {
      // the bars show the query state, so a header click rewrites the ORDER BY text and re-queries
      const orderBy = nextOrderByText(editorTab.table.orderBy, columns[columnIndex].name, additive, dialectOf(editorTab));
      void runTableTab(editorTab, { orderBy });
      return;
    }
    void applySortAndFilter(editorTab, resultTab, nextSortKeys(resultTab.sort, columnIndex, additive), resultTab.filter);
  };
  const startViewerResize = (pointerEvent: PointerEvent) => {
    pointerEvent.preventDefault();
    let lastX = pointerEvent.clientX;
    const move = (moveEvent: PointerEvent) => {
      setViewerWidth((previousWidth) => Math.max(160, previousWidth - (moveEvent.clientX - lastX)));
      lastX = moveEvent.clientX;
    };
    const stop = () => { window.removeEventListener("pointermove", move); window.removeEventListener("pointerup", stop); };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", stop);
  };

  const isFiltered = resultTab.filter !== "";
  const sortedFilteredLabel = resultTab.sort.length > 0 && isFiltered ? "sorted/filtered"
    : resultTab.sort.length > 0 ? "sorted" : isFiltered ? "filtered" : "";
  const selectedRows = selection ? selectedRowCount(selection.rectangle) : 0;
  const selectedColumns = selection ? selectedColumnCount(selection.rectangle) : 0;
  const selectionSum = selection ? sumOfSelection(resultTab.rows, columns, selection.rectangle) : undefined;

  return (
    <div class="flex min-h-0 flex-1 flex-col">
      {tableMode && <TableToolbar editorTab={editorTab} resultTab={resultTab} selection={selection} />}
      {tableMode && <TableBars editorTab={editorTab} />}
      {errorEvent?.sessionReset && (
        <div class="flex items-center gap-2 border-b border-warning/50 bg-warning/20 px-3 py-2 font-medium text-warning">
          <AlertTriangle size={16} /> {SESSION_RESET_MESSAGE}
        </div>
      )}
      {errorEvent && !errorEvent.cancelled && (
        <div class="border-b border-line bg-danger/15 px-3 py-2 font-mono text-[12px] text-danger">
          {errorEvent.readOnlyBlocked && <div class="mb-1 font-sans font-semibold">Blocked: this profile is read-only.</div>}
          <pre class="m-0 whitespace-pre-wrap">{errorEvent.message}</pre>
        </div>
      )}
      {!tableMode && hasGrid && (
        <ResultToolbar
          editorTab={editorTab} resultTab={resultTab} selection={selection} disabled={isRunning} isEditable={isEditable}
        />
      )}
      {showFilterBar && <FilterBar editorTab={editorTab} resultTab={resultTab} disabled={isRunning} />}
      <div class="flex min-h-0 flex-1">
        <div class="relative min-w-0 flex-1">
          {planText !== null ? (
            <pre
              class="m-0 h-full select-text overflow-auto whitespace-pre bg-grid-bg p-3 font-mono text-[12px] leading-[1.6] text-grid-text"
              data-testid="plan-text"
            >{planText}</pre>
          ) : hasGrid ? (
            <Grid
              resultTab={gridTab}
              scrollMemoryId={resultTab.id}
              dimmed={showingPrevious}
              selection={selection}
              onSelectionChange={setSelection}
              onHeaderSort={handleHeaderSort}
              onToggleColumnFilter={(columnIndex, anchorRect) => setFilterPopover(
                filterPopover?.columnIndex === columnIndex ? null : { columnIndex, anchorRect },
              )}
              onGridScroll={closeFilterPopover}
              filterPopoverColumnIndex={filterPopover?.columnIndex ?? null}
              filtersDisabled={isRunning}
              columnHasFilterTerm={(columnIndex) => hasColumnTerm(gridWhereTerms, gridTab.columns.value[columnIndex]?.name ?? "", dialectOf(editorTab))}
              foreignKeyNavigation={foreignKeyNavigation}
              outgoingKeyCountOf={(columnIndex) => outgoingKeysOfColumn(
                foreignKeysFor(editorTab.profileId, editorTab.database, columns[columnIndex]?.sourceTableOid), columns[columnIndex],
              ).length}
              selectionMenuItems={(menuRectangle) => gridMenuItemsFor(editorTab, resultTab, menuRectangle)}
            />
          ) : !errorEvent && !isRunning && summary ? (
            <div class="p-3 text-success">
              {summary.rowsAffected > 0 ? `OK — ${summary.rowsAffected.toLocaleString()} rows affected` : "OK"} · {elapsedText}
            </div>
          ) : null}
          {hasGrid && planText === null && <RowCountPill editorTab={editorTab} resultTab={resultTab} />}
          {hasGrid && planText === null && (
            <div class="pointer-events-none absolute bottom-3 right-4 z-20 flex items-center gap-3 rounded-full border border-grid-line bg-grid-pill px-3 py-0.5 text-[11px] text-grid-muted shadow-popup empty:hidden">
              {editTarget && !editTarget.editable && !isRunning && !errorEvent && (
                <span data-testid="readonly-reason">{readOnlyLabel(editTarget.reason)}</span>
              )}
              {sortedFilteredLabel && <span class="text-link" data-testid="sorted-filtered">{sortedFilteredLabel}</span>}
              {summary?.truncated && <span class="text-warning">first {resultTab.rowCap.toLocaleString()} rows (row cap)</span>}
              {selection && selectedRows * selectedColumns > 1 && (
                <span data-testid="selection-size">
                  {selectedRows.toLocaleString()} rows × {selectedColumns.toLocaleString()} cols selected
                </span>
              )}
              {selectionSum !== undefined && <span data-testid="selection-sum">{sumLabel(selectionSum)}</span>}
            </div>
          )}
        </div>
        {hasGrid && planText === null && (
          <>
            <div class="relative z-10 w-px shrink-0 cursor-col-resize bg-grid-line before:absolute before:-left-1 before:-right-1 before:inset-y-0 hover:bg-accent" onPointerDown={startViewerResize} />
            <div class="shrink-0 overflow-hidden bg-grid-bg" style={{ width: viewerWidth }}>
              <ValueViewer
                hasSelection={activeCell !== null}
                cellValue={selectedValue}
                columnName={activeCell ? columns[activeCell.columnIndex]?.name ?? "" : ""}
              />
            </div>
          </>
        )}
      </div>
      {filterPopover && (
        <ColumnFilterPopover
          key={filterPopover.columnIndex}
          editorTab={editorTab}
          resultTab={resultTab}
          columnIndex={filterPopover.columnIndex}
          anchorRect={filterPopover.anchorRect}
          onClose={closeFilterPopover}
        />
      )}
      {hasGrid && isEditable && <PendingChangesBar editorTab={editorTab} resultTab={resultTab} />}
    </div>
  );
}
