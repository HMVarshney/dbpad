import { useState } from "preact/hooks";
import { ChevronDown, EllipsisVertical, Loader2 } from "lucide-preact";
import { changeRowCap, fetchMoreRows } from "../state/runner";
import { ROW_CAP_OPTIONS, rowCap, type EditorTab, type ResultTab } from "../state/store";
import { showContextMenu } from "./explorer/ContextMenu";
import { retrievedLabel } from "./resultStatus";

/**
 * DataGrip's floating pill at the bottom centre of the grid: `4 rows ▾ ⋮`. ▾ holds the row cap and "Fetch 10× more";
 * ⋮ shows the timing details (only the total time is measured).
 */
export function RowCountPill({ editorTab, resultTab }: { editorTab: EditorTab; resultTab: ResultTab }) {
  const [showTiming, setShowTiming] = useState(false);
  const state = resultTab.state.value;
  const rowCount = resultTab.rowCount.value;
  const isRunning = state === "running";
  const isCancelled = resultTab.error.value?.cancelled === true;
  const countText = `${rowCount.toLocaleString()} ${rowCount === 1 ? "row" : "rows"}`;
  const label = isRunning ? (rowCount === 0 ? "Loading…" : `Loading… ${countText}`) : isCancelled ? `Cancelled · ${countText}` : countText;
  const isTruncated = resultTab.summary.value?.truncated === true;

  return (
    <div
      class="absolute bottom-3 left-1/2 z-30 flex -translate-x-1/2 items-center gap-1 rounded-full border border-grid-line bg-grid-pill px-3 py-0.5 text-[12px] text-grid-text shadow-popup"
      data-testid="row-count-pill"
    >
      {isRunning && <Loader2 size={12} class="animate-spin text-link" data-testid="row-count-spinner" />}
      <span data-testid="row-count">{label}</span>
      <button
        class="flex h-4 w-4 items-center justify-center rounded text-grid-muted hover:text-fg" data-testid="row-count-menu"
        aria-label="Rows" title="Row cap and fetching"
        onClick={(mouseEvent) => showContextMenu(mouseEvent, [
          ...ROW_CAP_OPTIONS.map((rowCapOption) => ({
            label: `${rowCap.value === rowCapOption ? "✓" : "\u2003"} Row cap: ${rowCapOption.toLocaleString()}`,
            onSelect: () => void changeRowCap(editorTab, rowCapOption),
          })),
          {
            label: `Fetch 10× more (${(resultTab.rowCap * 10).toLocaleString()} rows)`,
            separatorBefore: true,
            disabled: isRunning || !isTruncated,
            title: isTruncated ? undefined : "The whole result is loaded",
            onSelect: () => void fetchMoreRows(editorTab, resultTab),
          },
        ])}
      >
        <ChevronDown size={12} />
      </button>
      <button
        class={`flex h-4 w-4 items-center justify-center rounded text-grid-muted hover:text-fg ${showTiming ? "!text-fg" : ""}`}
        data-testid="row-count-timing" aria-label="Timing details" title="Timing details"
        onClick={() => setShowTiming(!showTiming)}
      >
        <EllipsisVertical size={12} />
      </button>
      {showTiming && !isRunning && (
        <span class="border-l border-grid-line pl-2 text-grid-muted" data-testid="status-line">
          {retrievedLabel(rowCount, resultTab.elapsedMs.value)}
        </span>
      )}
    </div>
  );
}
