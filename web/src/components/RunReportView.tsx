import { useRef, useState } from "preact/hooks";
import { useVirtualizer } from "@tanstack/react-virtual";
import { Ban, Check, Circle, Loader2, Minus, X } from "lucide-preact";
import type { StatementStatus } from "../state/batchRun";
import { editorViewFor } from "../state/editorRegistry";
import {
  entryRows, errorsText, finishedCount, firstLine, modeLabel, reportText, reportTotals, type ReportEntry, type RunReport,
} from "../state/runReport";
import { runtimeFor, type EditorTab } from "../state/store";
import { writeClipboardText } from "./gridSelection";

type ReportFilter = "all" | "done" | "failed" | "cancelled" | "notRun";

const ROW_HEIGHT = 26;

function StatusIcon({ status }: { status: StatementStatus }) {
  if (status === "done") return <Check size={13} class="text-green-400" />;
  if (status === "failed") return <X size={13} class="text-red-400" />;
  if (status === "cancelled") return <Ban size={13} class="text-amber-300" />;
  if (status === "running") return <Loader2 size={13} class="animate-spin text-yellow-400" />;
  if (status === "queued") return <Circle size={11} class="text-fg-muted" />;
  return <Minus size={13} class="text-fg-muted" />;
}

/** Selects the statement in the editor, unless the text there is no longer that statement. */
function selectInEditor(editorTab: EditorTab, entry: ReportEntry): void {
  const editorView = editorViewFor(editorTab.id);
  if (!editorView || entry.end > editorView.state.doc.length || editorView.state.sliceDoc(entry.start, entry.end) !== entry.text) return;
  editorView.dispatch({ selection: { anchor: entry.start, head: entry.end }, scrollIntoView: true });
}

/** Progress of a running batch, and its report once it settled. */
export function RunReportView({ editorTab, report }: { editorTab: EditorTab; report: RunReport }) {
  const [filter, setFilter] = useState<ReportFilter>("all");
  const [selectedNumber, setSelectedNumber] = useState<number | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const tabRuntime = runtimeFor(editorTab.id);
  const keptResultIds = new Set(tabRuntime.resultTabs.value.map((resultTab) => resultTab.id));
  const totals = reportTotals(report.entries);
  const shownEntries = filter === "all" ? report.entries : report.entries.filter((entry) => entry.status === filter);
  const rowVirtualizer = useVirtualizer({
    count: shownEntries.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    getItemKey: (rowIndex) => shownEntries[rowIndex].number,
    overscan: 8,
  });

  const filters: { value: ReportFilter; label: string; count: number }[] = [
    { value: "all", label: "All", count: totals.total },
    { value: "done", label: "Succeeded", count: totals.succeeded },
    { value: "failed", label: "Failed", count: totals.failed },
    ...(totals.cancelled > 0 ? [{ value: "cancelled" as const, label: "Cancelled", count: totals.cancelled }] : []),
    { value: "notRun", label: "Not run", count: totals.notRun },
  ];
  const elapsedText = report.elapsedMs < 10_000 ? `${Math.round(report.elapsedMs)} ms` : `${(report.elapsedMs / 1000).toFixed(1)} s`;

  return (
    <div class="flex min-h-0 flex-1 flex-col" data-testid="run-report">
      <div class="shrink-0 border-b border-line px-3 py-1.5">
        <div class="flex flex-wrap items-center gap-x-4 gap-y-1">
          <span class="font-semibold" data-testid="run-report-title">
            {report.finished ? "Run report" : `Running ${finishedCount(totals)}/${totals.total}`}
          </span>
          <span class="flex flex-wrap gap-x-3" data-testid="run-report-counts">
            <span class="text-green-400">{totals.succeeded} succeeded</span>
            <span class={totals.failed > 0 ? "text-red-400" : "text-fg-muted"}>{totals.failed} failed</span>
            {report.finished ? (
              <>
                <span class={totals.cancelled > 0 ? "text-amber-300" : "text-fg-muted"}>{totals.cancelled} cancelled</span>
                <span class="text-fg-muted">{totals.notRun} not run</span>
              </>
            ) : <span class="text-yellow-400">{totals.running} running</span>}
            <span class="text-fg-muted">of {totals.total}</span>
          </span>
          <span class="text-fg-muted">{elapsedText}</span>
        </div>
        <div class="text-[11px] text-fg-muted" data-testid="run-report-details">
          {modeLabel(report)} · started {new Date(report.startedAtEpochMs).toLocaleTimeString()} · {report.connectionName}
          {report.database && ` · ${report.database}`} · {totals.rowsReturned.toLocaleString()} rows returned,{" "}
          {totals.rowsAffected.toLocaleString()} affected
        </div>
        {report.fallbackNotice && <div class="text-amber-300" data-testid="run-report-fallback">{report.fallbackNotice}</div>}
        {report.stopReason && <div class="text-amber-300" data-testid="run-report-stop">{report.stopReason}</div>}
        <div class="mt-1 flex flex-wrap items-center gap-1">
          {filters.map((option) => (
            <button
              key={option.value} class={`btn !py-0.5 ${filter === option.value ? "!bg-bg-3" : "text-fg-muted"}`}
              data-testid={`run-filter-${option.value}`} aria-pressed={filter === option.value}
              onClick={() => { setFilter(option.value); if (scrollRef.current) scrollRef.current.scrollTop = 0; }}
            >
              {option.label} {option.count}
            </button>
          ))}
          <button
            class="btn ml-auto !py-0.5" disabled={totals.failed === 0} data-testid="run-copy-errors"
            onClick={() => void writeClipboardText(errorsText(report.entries))}
          >
            Copy errors
          </button>
          <button class="btn !py-0.5" data-testid="run-copy-report" onClick={() => void writeClipboardText(reportText(report.entries))}>
            Copy report
          </button>
        </div>
      </div>
      <div ref={scrollRef} class="min-h-0 flex-1 overflow-auto font-mono text-[11px]">
        <div class="relative w-full" style={{ height: rowVirtualizer.getTotalSize() }}>
          {rowVirtualizer.getVirtualItems().map((virtualRow) => {
            const entry = shownEntries[virtualRow.index];
            if (!entry) return null;
            const rows = entryRows(entry);
            const isFailed = entry.status === "failed";
            const isSelected = entry.number === selectedNumber;
            return (
              <div
                key={virtualRow.key} data-index={virtualRow.index} ref={rowVirtualizer.measureElement}
                class={`absolute left-0 top-0 w-full cursor-pointer border-b border-line/50 px-3 py-1 ${isSelected ? "bg-bg-3" : "hover:bg-bg-2"}`}
                style={{ transform: `translateY(${virtualRow.start}px)` }}
                data-testid="run-report-row" data-status={entry.status}
                onClick={(clickEvent) => {
                  // selecting error text must not move the editor selection (text selected elsewhere doesn't matter)
                  const textSelection = window.getSelection();
                  if (textSelection && !textSelection.isCollapsed && clickEvent.currentTarget.contains(textSelection.anchorNode)) return;
                  setSelectedNumber(entry.number);
                  selectInEditor(editorTab, entry);
                }}
              >
                <div class="flex items-center gap-2">
                  <span class="w-9 shrink-0 text-right text-fg-muted">{entry.number}</span>
                  <span class="flex w-4 shrink-0 justify-center" title={entry.status}><StatusIcon status={entry.status} /></span>
                  <span class="min-w-0 flex-1 truncate" title={entry.text}>{firstLine(entry.text)}</span>
                  {!isFailed && entry.errorMessage && (
                    <span class={`max-w-[35%] text-amber-300 ${isSelected ? "whitespace-pre-wrap" : "truncate"}`} title={entry.errorMessage}>
                      {entry.errorMessage}
                    </span>
                  )}
                  <span class="w-20 shrink-0 text-right text-fg-muted">{rows === null ? "" : `${rows.toLocaleString()} row${rows === 1 ? "" : "s"}`}</span>
                  <span class="w-16 shrink-0 text-right text-fg-muted">
                    {entry.durationMs === null ? "" : `${Math.round(entry.durationMs)} ms`}
                  </span>
                  <span class="w-16 shrink-0 text-right">
                    {entry.resultId !== null && keptResultIds.has(entry.resultId) ? (
                      <button
                        class="btn !px-1 !py-0 font-sans" data-testid="run-report-result"
                        onClick={(clickEvent) => {
                          clickEvent.stopPropagation();
                          tabRuntime.userPickedView = true;
                          tabRuntime.activeResultId.value = entry.resultId;
                        }}
                      >
                        Result
                      </button>
                    ) : entry.hasResultSet && <span class="font-sans text-fg-muted">not kept</span>}
                  </span>
                </div>
                {isFailed && (
                  <div class="ml-[60px] cursor-text select-text whitespace-pre-wrap break-words text-red-400" data-testid="run-report-error">
                    {entry.errorMessage}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
