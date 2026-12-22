import { useState } from "preact/hooks";
import { ArrowDownUp, Funnel, X } from "lucide-preact";
import { applySortAndFilter } from "../state/runner";
import type { EditorTab, ResultTab } from "../state/store";

interface FilterBarProps {
  editorTab: EditorTab;
  resultTab: ResultTab;
  disabled: boolean;
}

/** WHERE input + active sort summary; applying re-runs the original statement wrapped (server-side). */
export function FilterBar({ editorTab, resultTab, disabled }: FilterBarProps) {
  const [draftFilter, setDraftFilter] = useState(resultTab.filter);
  const columns = resultTab.columns.value;

  const applyFilter = (filterText: string) => {
    if (disabled) return;
    void applySortAndFilter(editorTab, resultTab, resultTab.sort, filterText.trim());
  };
  const clearFilter = () => {
    setDraftFilter("");
    if (resultTab.filter !== "") applyFilter("");
  };
  const handleKeyDown = (keyboardEvent: KeyboardEvent) => {
    if (keyboardEvent.key === "Enter") {
      keyboardEvent.preventDefault();
      if (draftFilter.trim() !== resultTab.filter) applyFilter(draftFilter);
    } else if (keyboardEvent.key === "Escape") {
      keyboardEvent.preventDefault();
      clearFilter();
    }
  };

  return (
    <div class="flex min-h-6 shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-grid-line bg-grid-bg px-2" data-testid="filter-bar">
      <Funnel size={12} class="shrink-0 text-grid-muted" />
      <span class="shrink-0 font-mono text-[12px] text-grid-keyword">WHERE</span>
      <div class="flex min-w-[200px] flex-1 items-center gap-1">
        <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
          class="min-w-0 flex-1 bg-transparent py-0.5 font-mono text-[12px] text-grid-text outline-none placeholder:text-grid-null"
          data-testid="filter-input"
          placeholder="id = 5 AND status = 'open'"
          autocomplete="off"
          value={draftFilter}
          onInput={(inputEvent) => setDraftFilter(inputEvent.currentTarget.value)}
          onKeyDown={handleKeyDown}
        />
        {(draftFilter !== "" || resultTab.filter !== "") && (
          <button class="btn !p-0.5" title="Clear filter (Esc)" data-testid="filter-clear" onClick={clearFilter}>
            <X size={12} />
          </button>
        )}
      </div>
      {resultTab.sort.length > 0 && (
        <div class="flex shrink-0 items-center gap-1 text-fg-muted" data-testid="sort-summary">
          <ArrowDownUp size={12} />
          <span class="font-mono text-[11px]">
            ORDER BY {resultTab.sort.map((sortKey) => (
              `${columns[sortKey.columnIndex]?.name ?? `#${sortKey.columnIndex + 1}`} ${sortKey.direction === "asc" ? "▲" : "▼"}`
            )).join(", ")}
          </span>
          <button
            class="btn !p-0.5"
            title="Clear sort"
            disabled={disabled}
            onClick={() => void applySortAndFilter(editorTab, resultTab, [], resultTab.filter)}
          >
            <X size={12} />
          </button>
        </div>
      )}
    </div>
  );
}
