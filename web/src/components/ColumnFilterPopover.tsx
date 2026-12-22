import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { applySortAndFilter, dialectOf } from "../state/runner";
import { loadColumnValues, type ColumnValueCount, type ColumnValuesLoad } from "../state/columnValues";
import type { EditorTab, ResultTab } from "../state/store";
import { displayText } from "./cellFormat";
import { buildColumnTerm, COMPARISON_OPERATORS, VALUES_LIMIT, type ColumnCondition, type ComparisonOperator } from "./columnFilters";
import { cellValueText } from "./sqlLiterals";
import { checkedValueKeys, NULL_VALUE_KEY, replaceColumnTerms, splitWhereTerms } from "./whereTerms";

type DraftOperator = ComparisonOperator | "isNull" | "isNotNull";

const POPOVER_WIDTH = 300;
const SEARCH_DEBOUNCE_MS = 300;

interface ColumnFilterPopoverProps {
  editorTab: EditorTab;
  resultTab: ResultTab;
  columnIndex: number;
  /** Bounding box of the header cell the popover hangs from (viewport coordinates, taken when opened). */
  anchorRect: DOMRect;
  onClose: () => void;
}

interface ValueOption {
  /** The value as text, or NULL_VALUE_KEY for SQL NULL. */
  tickKey: string;
  label: string;
  rowCount: number;
}

type ValuesState =
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "loaded"; options: ValueOption[] };

function toValueOption(valueCount: ColumnValueCount): ValueOption {
  return {
    tickKey: valueCount.value === null ? NULL_VALUE_KEY : cellValueText(valueCount.value),
    label: displayText(valueCount.value),
    rowCount: valueCount.rowCount,
  };
}

/**
 * Condition + most-frequent-values editor for one column. Applying writes the condition into the WHERE text (replacing
 * the text's existing terms about this column) and re-queries, exactly as if the text had been edited and Enter pressed.
 */
export function ColumnFilterPopover({ editorTab, resultTab, columnIndex, anchorRect, onClose }: ColumnFilterPopoverProps) {
  const column = resultTab.columns.value[columnIndex];
  const dialect = dialectOf(editorTab);
  const popoverRef = useRef<HTMLDivElement>(null);
  const valueInputRef = useRef<HTMLInputElement>(null);
  const valuesLoadRef = useRef<ColumnValuesLoad | null>(null);

  const [operator, setOperator] = useState<DraftOperator>("=");
  const [valueText, setValueText] = useState("");
  // the values of the column's existing `=` / `IN (…)` term in the WHERE text are pre-checked (nothing when it is anything else)
  const [tickedKeys, setTickedKeys] = useState<ReadonlySet<string>>(() => (
    new Set(column ? checkedValueKeys(splitWhereTerms(resultTab.filter, dialect), column.name, dialect) ?? [] : [])
  ));
  const [searchText, setSearchText] = useState("");
  const [valuesState, setValuesState] = useState<ValuesState>({ status: "loading" });
  // the server's answer for the typed search; null while the loaded top values are enough
  const [searchState, setSearchState] = useState<ValuesState | null>(null);
  const isClosingRef = useRef(false);
  const isRunning = resultTab.state.value === "running";

  // Load the column's top values once on open; closing cancels the query if it is still running.
  useEffect(() => {
    if (!column) return;
    let isStale = false;
    const valuesLoad = loadColumnValues(editorTab, resultTab, column);
    valuesLoadRef.current = valuesLoad;
    valuesLoad.result.then(
      (valueCounts) => { if (!isStale) setValuesState({ status: "loaded", options: valueCounts.map(toValueOption) }); },
      (loadError: unknown) => {
        if (isStale) return;
        setValuesState({ status: "error", message: loadError instanceof Error ? loadError.message : String(loadError) });
      },
    );
    return () => { isStale = true; valuesLoad.cancel(); };
  }, []);

  // The top list may be cut off at VALUES_LIMIT, so typing searches the whole column on the server (debounced, one query at
  // a time: the tab has a single session). A complete list is filtered locally without a query.
  const needle = searchText.trim();
  const isTopListComplete = valuesState.status === "loaded" && valuesState.options.length < VALUES_LIMIT;
  const needsServerSearch = needle !== "" && valuesState.status !== "loading" && !isTopListComplete;
  useEffect(() => {
    if (!column || !needsServerSearch) { setSearchState(null); return; }
    let isStale = false;
    let searchLoad: ColumnValuesLoad | null = null;
    setSearchState({ status: "loading" });
    const debounceTimer = setTimeout(async () => {
      await valuesLoadRef.current?.result.catch(() => {}); // the superseded search must release the tab first
      if (isStale || isClosingRef.current) return;
      searchLoad = loadColumnValues(editorTab, resultTab, column, needle);
      valuesLoadRef.current = searchLoad;
      try {
        const valueCounts = await searchLoad.result;
        if (!isStale) setSearchState({ status: "loaded", options: valueCounts.map(toValueOption) });
      } catch (searchError) {
        if (!isStale) setSearchState({ status: "error", message: searchError instanceof Error ? searchError.message : String(searchError) });
      }
    }, SEARCH_DEBOUNCE_MS);
    return () => { isStale = true; clearTimeout(debounceTimer); searchLoad?.cancel(); };
  }, [needle, needsServerSearch]);

  // Esc and outside clicks close; the funnel buttons handle their own toggling.
  // Layout effect: the listeners must exist as soon as the popover is visible.
  useLayoutEffect(() => {
    const handleKeyDown = (keyboardEvent: KeyboardEvent) => {
      if (keyboardEvent.key === "Escape") { keyboardEvent.preventDefault(); onClose(); }
    };
    const handleMouseDown = (mouseEvent: MouseEvent) => {
      const target = mouseEvent.target as Element | null;
      if (popoverRef.current?.contains(target) || target?.closest("[data-testid='column-filter-funnel']")) return;
      onClose();
    };
    document.addEventListener("keydown", handleKeyDown);
    document.addEventListener("mousedown", handleMouseDown);
    return () => {
      document.removeEventListener("keydown", handleKeyDown);
      document.removeEventListener("mousedown", handleMouseDown);
    };
  }, [onClose]);

  useEffect(() => { valueInputRef.current?.focus(); }, []);

  // matches among the loaded top values show at once (they also match on the displayed text, e.g. formatted timestamps);
  // the server's matches join them when they arrive
  const visibleOptions = useMemo(() => {
    const topOptions = valuesState.status === "loaded" ? valuesState.options : [];
    if (needle === "") return topOptions;
    const localMatches = topOptions.filter((option) => option.label.toLowerCase().includes(needle.toLowerCase()));
    if (searchState?.status !== "loaded") return localMatches;
    const serverKeys = new Set(searchState.options.map((option) => option.tickKey));
    return [...searchState.options, ...localMatches.filter((option) => !serverKeys.has(option.tickKey))]
      .sort((leftOption, rightOption) => rightOption.rowCount - leftOption.rowCount);
  }, [valuesState, searchState, needle]);
  const listState = needsServerSearch ? searchState ?? { status: "loading" as const } : valuesState;
  const valuesFooter = (): string => {
    if (listState.status !== "loaded") return "";
    if (needle === "") return isTopListComplete ? `All ${listState.options.length} values` : `Top ${VALUES_LIMIT} values by row count; type to search all`;
    if (needsServerSearch && listState.options.length >= VALUES_LIMIT) return `Top ${VALUES_LIMIT} matches by row count; type more to narrow`;
    return `${visibleOptions.length} ${visibleOptions.length === 1 ? "match" : "matches"} in all values`;
  };

  if (!column) return null;

  const needsValue = operator !== "isNull" && operator !== "isNotNull";
  const conditionFromDraft = (): ColumnCondition | null => {
    if (!needsValue) return { operator };
    return valueText === "" ? null : { operator, value: valueText };
  };
  const conditionFromTicks = (): ColumnCondition | null => {
    if (tickedKeys.size === 0) return null;
    const values = [...tickedKeys].filter((tickKey) => tickKey !== NULL_VALUE_KEY);
    return { operator: "in", values, includeNull: tickedKeys.has(NULL_VALUE_KEY) };
  };

  /** Closes, waits for an unfinished values query to release the tab, then re-queries with `nextWhereText`. */
  const requery = async (nextWhereText: string) => {
    const pendingValuesLoad = valuesLoadRef.current;
    isClosingRef.current = true;
    onClose();
    pendingValuesLoad?.cancel();
    await pendingValuesLoad?.result.catch(() => {});
    await applySortAndFilter(editorTab, resultTab, resultTab.sort, nextWhereText);
  };
  const applyCondition = (condition: ColumnCondition | null) => {
    if (!condition || isRunning) return;
    const conditionTerm = buildColumnTerm(column.name, column.type, condition, dialect);
    if (conditionTerm === "") return;
    void requery(replaceColumnTerms(resultTab.filter, column.name, conditionTerm, dialect));
  };
  // ticked values win over the typed condition; Enter in the value box always applies the typed condition
  const applyFromButton = () => applyCondition(conditionFromTicks() ?? conditionFromDraft());
  const clearColumn = () => {
    const clearedWhereText = replaceColumnTerms(resultTab.filter, column.name, null, dialect);
    if (clearedWhereText !== resultTab.filter && !isRunning) void requery(clearedWhereText);
    else onClose();
  };
  const toggleTick = (tickKey: string) => {
    const nextTicks = new Set(tickedKeys);
    if (!nextTicks.delete(tickKey)) nextTicks.add(tickKey);
    setTickedKeys(nextTicks);
  };

  const left = Math.max(4, Math.min(anchorRect.left, window.innerWidth - POPOVER_WIDTH - 4));
  const canApply = !isRunning && (tickedKeys.size > 0 || conditionFromDraft() !== null);

  return (
    <div
      ref={popoverRef}
      class="fixed z-50 select-text popup p-2 font-sans text-[12px] text-fg"
      style={{ top: anchorRect.bottom + 2, left, width: POPOVER_WIDTH }}
      data-testid="column-filter-popover"
    >
      <div class="mb-1 truncate font-semibold" title={`${column.name} (${column.type})`}>
        Filter: {column.name} <span class="font-normal text-fg-muted">{column.type}</span>
      </div>
      <div class="flex items-center gap-1">
        <select
          class="rounded border border-control bg-field px-1 py-0.5 text-fg"
          data-testid="filter-operator"
          value={operator}
          onChange={(changeEvent) => setOperator(changeEvent.currentTarget.value as DraftOperator)}
        >
          {COMPARISON_OPERATORS.map((entry) => <option key={entry.operator} value={entry.operator}>{entry.label}</option>)}
          <option value="isNull">is NULL</option>
          <option value="isNotNull">is not NULL</option>
        </select>
        {needsValue && (
          <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
            ref={valueInputRef}
            class="min-w-0 flex-1 rounded border border-control bg-field px-1.5 py-0.5 font-mono text-fg outline-none focus:border-accent focus:ring-1 focus:ring-accent"
            data-testid="filter-value"
            placeholder="value"
            autocomplete="off"
            value={valueText}
            onInput={(inputEvent) => setValueText(inputEvent.currentTarget.value)}
            onKeyDown={(keyboardEvent) => {
              if (keyboardEvent.key === "Enter") { keyboardEvent.preventDefault(); applyCondition(conditionFromDraft()); }
            }}
          />
        )}
      </div>
      <div class="mt-2 border-t border-line pt-2">
        <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
          class="mb-1 w-full rounded border border-control bg-field px-1.5 py-0.5 outline-none focus:border-accent focus:ring-1 focus:ring-accent"
          data-testid="filter-values-search"
          placeholder="Search values…"
          autocomplete="off"
          value={searchText}
          onInput={(inputEvent) => setSearchText(inputEvent.currentTarget.value)}
        />
        <div class="max-h-48 overflow-auto rounded border border-control bg-field" data-testid="filter-values-list">
          {listState.status === "loading" && (
            <div class="p-2 text-fg-muted" data-testid="filter-values-loading">{needsServerSearch ? "Searching all values…" : "Loading values…"}</div>
          )}
          {listState.status === "error" && <div class="whitespace-pre-wrap p-2 text-danger">{listState.message}</div>}
          {listState.status === "loaded" && visibleOptions.length === 0 && (
            <div class="p-2 text-fg-muted">{needle === "" ? "No values" : "No matches"}</div>
          )}
          {visibleOptions.map((option) => (
            <label key={option.tickKey} class="flex cursor-pointer items-center gap-1.5 px-1.5 py-0.5 hover:bg-bg-3">
              <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
                type="checkbox"
                data-testid="filter-value-option"
                checked={tickedKeys.has(option.tickKey)}
                onChange={() => toggleTick(option.tickKey)}
              />
              <span class={`min-w-0 flex-1 truncate font-mono ${option.tickKey === NULL_VALUE_KEY ? "italic text-fg-muted" : ""}`} title={option.label}>
                {option.label}
              </span>
              <span class="shrink-0 text-fg-muted">{option.rowCount.toLocaleString()}</span>
            </label>
          ))}
        </div>
        {listState.status === "loaded" && (
          <div class="mt-0.5 text-[10px] text-fg-muted" data-testid="filter-values-footer">{valuesFooter()}</div>
        )}
      </div>
      <div class="mt-2 flex justify-end gap-1">
        <button class="btn border border-line" data-testid="filter-clear-column" onClick={clearColumn}>Clear</button>
        <button
          class="btn-primary"
          data-testid="filter-apply"
          disabled={!canApply}
          onClick={applyFromButton}
        >
          Apply
        </button>
      </div>
    </div>
  );
}
