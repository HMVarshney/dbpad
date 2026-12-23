import { useEffect, useState } from "preact/hooks";
import { Check, Copy, Minus, Plus, RefreshCw, Undo2, X } from "lucide-preact";
import { copyText } from "../../state/explorer";
import { withCellValue, withNewRow, withRowsDeleted } from "../../state/edits";
import { supportsAdd, supportsRemove } from "../../state/redisEdits";
import {
  filterRedisKeyTab, isReadOnlyRedisTab, loadMoreRedisValue, loadRedisKeyTab, redisKeyPendingCountReactive, redisKeyStateFor,
  refreshRedisKeyTab, revertRedisKeyEdits, submitRedisKeyEdits, redisApplyDialogTabId,
} from "../../state/redisKeyTab";
import { findProfile, type EditorTab, type ResultTab } from "../../state/store";
import type { CellValue, RedisKeyDetail } from "../../types";
import { Grid, type GridSelection } from "../Grid";
import { ValueViewer } from "../ValueViewer";
import { formatBytes, formatTtlLong, lengthLabel, parseTtlInput } from "./redisValues";
import { RedisAddDialog } from "./RedisAddDialog";
import { RedisApplyDialog } from "./RedisApplyDialog";
import { RedisStringPanel } from "./RedisStringPanel";

const TYPE_BADGE_CLASS: Record<string, string> = {
  string: "bg-hue-green/20 text-hue-green",
  hash: "bg-hue-blue/20 text-hue-blue",
  list: "bg-hue-amber/20 text-hue-amber",
  set: "bg-hue-purple/20 text-hue-purple",
  zset: "bg-hue-pink/20 text-hue-pink",
  stream: "bg-hue-orange/20 text-hue-orange",
};

export function typeBadgeClass(keyType: string): string {
  return TYPE_BADGE_CLASS[keyType] ?? "bg-bg-3 text-fg-muted";
}

function noop(): void { /* headers of a key page do not sort or filter */ }

/** `name · hash · 23m · 1,204 fields · 4.1 KiB · listpack · ⟳`: the header strip of a key tab. */
function KeyHeader({ editorTab, detail }: { editorTab: EditorTab; detail: RedisKeyDetail | null }) {
  const state = redisKeyStateFor(editorTab.id);
  const keyName = editorTab.redisKey?.key ?? "";
  const [copied, setCopied] = useState(false);
  const [editingTtl, setEditingTtl] = useState(false);
  const [ttlText, setTtlText] = useState("");
  const [ttlProblem, setTtlProblem] = useState("");
  const readOnly = isReadOnlyRedisTab(editorTab);
  const ttlDraft = state.ttlDraft.value;
  const isLoading = state.status.value === "loading";

  const copyName = async () => {
    await copyText(keyName);
    setCopied(true);
    setTimeout(() => setCopied(false), 1200);
  };
  const commitTtl = () => {
    const parsed = parseTtlInput(ttlText);
    if ("error" in parsed) { setTtlProblem(parsed.error); return; }
    // asking for what the key already has is not a change
    const unchanged = detail !== null && ((parsed.op === "persist" && detail.ttlMs === -1));
    state.ttlDraft.value = unchanged ? undefined : parsed;
    setEditingTtl(false);
    setTtlProblem("");
  };
  const ttlLabel = ttlDraft
    ? (ttlDraft.op === "persist" ? "no expiry" : formatTtlLong(ttlDraft.ttlMs))
    : detail ? formatTtlLong(detail.ttlMs) : "";

  return (
    <div class="flex h-9 shrink-0 items-center gap-3 border-b border-grid-line bg-bg-1 px-3" data-testid="redis-key-header">
      <span class="truncate font-mono text-[13px] font-medium" data-testid="redis-key-name" title={keyName}>{keyName}</span>
      <button class="btn !p-0.5" aria-label="Copy key name" title="Copy key name" data-testid="redis-copy-key" onClick={() => void copyName()}>
        {copied ? <Check size={13} /> : <Copy size={13} />}
      </button>
      {detail && (
        <>
          <span class={`rounded px-1.5 py-0.5 text-[11px] font-semibold uppercase ${typeBadgeClass(detail.type)}`} data-testid="redis-key-type">
            {detail.type}
          </span>
          {editingTtl ? (
            <span class="relative flex items-center gap-1">
              <input
                ref={(inputElement) => inputElement?.focus()}
                data-testid="redis-ttl-input" autoCapitalize="off" autoCorrect="off" spellcheck={false} autocomplete="off"
                class="w-32 rounded border border-control bg-field px-1.5 py-0.5 font-mono text-[12px] outline-none focus:border-accent focus:ring-1 focus:ring-accent"
                placeholder="90, 5m, no expiry" value={ttlText}
                onInput={(inputEvent) => { setTtlText(inputEvent.currentTarget.value); setTtlProblem(""); }}
                onKeyDown={(keyboardEvent) => {
                  if (keyboardEvent.key === "Enter") commitTtl();
                  if (keyboardEvent.key === "Escape") { keyboardEvent.stopPropagation(); setEditingTtl(false); setTtlProblem(""); }
                }}
              />
              <button class="btn !p-0.5" aria-label="Set TTL" data-testid="redis-ttl-ok" onClick={commitTtl}><Check size={13} class="text-success" /></button>
              <button class="btn !p-0.5" aria-label="Cancel" onClick={() => { setEditingTtl(false); setTtlProblem(""); }}><X size={13} /></button>
              {ttlProblem && (
                <span class="absolute left-0 top-full z-50 mt-1 whitespace-nowrap rounded border border-danger/60 bg-bg-2 px-2 py-0.5 text-danger" role="alert">{ttlProblem}</span>
              )}
            </span>
          ) : (
            <button
              class={`rounded px-1.5 py-0.5 text-[12px] ${readOnly ? "cursor-default" : "hover:bg-bg-3"} ${ttlDraft ? "bg-grid-updated text-fg" : "text-fg-muted"}`}
              data-testid="redis-ttl" disabled={readOnly}
              title={readOnly ? "Time to live (read-only connection)" : "Click to change the time to live"}
              onClick={() => {
                setTtlText(detail.ttlMs >= 0 ? String(Math.ceil(detail.ttlMs / 1000)) : "");
                setEditingTtl(true);
              }}
            >
              TTL {ttlLabel}
            </button>
          )}
          <span class="text-[12px] text-fg-muted" data-testid="redis-key-length">{lengthLabel(detail.type, detail.length)}</span>
          {detail.memoryBytes !== undefined && <span class="text-[12px] text-fg-muted" data-testid="redis-key-memory">{formatBytes(detail.memoryBytes)}</span>}
          {detail.encoding && <span class="text-[12px] text-fg-muted" data-testid="redis-key-encoding">{detail.encoding}</span>}
        </>
      )}
      <span class="flex-1" />
      <button
        class="btn" data-testid="redis-key-refresh" disabled={isLoading} title="Reload the key"
        onClick={() => void refreshRedisKeyTab(editorTab)}
      >
        <RefreshCw size={13} class={isLoading ? "animate-spin text-link" : "text-success"} /> Refresh
      </button>
    </div>
  );
}

/** `+ − ↶` and the MATCH filter above a key's grid. */
function GridToolbar(
  { editorTab, resultTab, keyType, selection, onAdd }: {
    editorTab: EditorTab; resultTab: ResultTab; keyType: string; selection: GridSelection | null; onAdd: () => void;
  },
) {
  const state = redisKeyStateFor(editorTab.id);
  const readOnly = isReadOnlyRedisTab(editorTab);
  const [filterText, setFilterText] = useState(state.filter.value);
  useEffect(() => setFilterText(state.filter.value), [state.filter.value]);
  const supportsFilter = keyType === "hash" || keyType === "set";
  const canAdd = !readOnly && supportsAdd(keyType);
  const canRemove = !readOnly && supportsRemove(keyType);
  const removeSelectedRows = () => {
    if (!selection) return;
    const { firstRow, lastRow } = selection.rectangle;
    resultTab.pending.value = withRowsDeleted(resultTab.pending.peek(), resultTab.rowCount.peek(), firstRow, lastRow);
  };
  return (
    <div class="flex h-8 shrink-0 items-center gap-1 border-b border-grid-line bg-bg-1 px-2" data-testid="redis-grid-toolbar">
      {!readOnly && (
        <>
          <button
            class="grid-tool" data-testid="redis-add" aria-label="Add" disabled={!canAdd}
            title={canAdd ? "Add an element" : `Elements cannot be added to a ${keyType}`} onClick={onAdd}
          ><Plus size={15} class="text-success" /></button>
          <button
            class="grid-tool" data-testid="redis-remove" aria-label="Remove selected" disabled={!canRemove || !selection}
            title={canRemove ? "Remove the selected rows" : "A list has no remove by position in dbpad"} onClick={removeSelectedRows}
          ><Minus size={15} class="text-danger" /></button>
          <button
            class="grid-tool" data-testid="redis-revert" aria-label="Revert" title="Revert all pending changes"
            onClick={() => revertRedisKeyEdits(editorTab)}
          ><Undo2 size={14} /></button>
          <span class="mx-1 h-4 border-l border-grid-line" />
        </>
      )}
      {supportsFilter && (
        <span class="relative flex items-center">
          <input
            data-testid="redis-filter" autoCapitalize="off" autoCorrect="off" spellcheck={false} autocomplete="off"
            class="w-56 rounded border border-control bg-field py-0.5 pl-2 pr-6 text-[12px] outline-none focus:border-accent focus:ring-1 focus:ring-accent"
            placeholder={keyType === "hash" ? "Filter fields (MATCH)" : "Filter members (MATCH)"} value={filterText}
            onInput={(inputEvent) => setFilterText(inputEvent.currentTarget.value)}
            onKeyDown={(keyboardEvent) => { if (keyboardEvent.key === "Enter") void filterRedisKeyTab(editorTab, filterText); }}
          />
          {filterText !== "" && (
            <button
              class="btn absolute right-0.5 !p-0.5" aria-label="Clear filter" title="Clear filter"
              onClick={() => { setFilterText(""); void filterRedisKeyTab(editorTab, ""); }}
            ><X size={12} /></button>
          )}
        </span>
      )}
    </div>
  );
}

/** The floating pill at the bottom of the grid: the number of rows loaded and "Load more" (the fetch-more of a key page). */
function RedisRowCountPill({ editorTab, resultTab }: { editorTab: EditorTab; resultTab: ResultTab }) {
  const state = redisKeyStateFor(editorTab.id);
  const rowCount = resultTab.rowCount.value;
  const hasMore = state.next.value !== undefined;
  const loadingMore = state.loadingMore.value;
  return (
    <div
      class="absolute bottom-3 left-1/2 z-30 flex -translate-x-1/2 items-center gap-2 rounded-full border border-grid-line bg-grid-pill px-3 py-0.5 text-[12px] text-grid-text shadow-popup"
      data-testid="row-count-pill"
    >
      <span data-testid="row-count">{`${rowCount.toLocaleString("en-US")} ${rowCount === 1 ? "row" : "rows"}${hasMore ? " loaded" : ""}`}</span>
      {hasMore && (
        <button
          class="rounded px-1 text-link hover:underline disabled:opacity-60" data-testid="redis-load-more" disabled={loadingMore}
          onClick={() => void loadMoreRedisValue(editorTab)}
        >{loadingMore ? "Loading…" : "Load more"}</button>
      )}
    </div>
  );
}

function KeyGrid({ editorTab, resultTab, keyType }: { editorTab: EditorTab; resultTab: ResultTab; keyType: string }) {
  const [selection, setSelection] = useState<GridSelection | null>(null);
  const [viewerWidth, setViewerWidth] = useState(300);
  const [adding, setAdding] = useState(false);
  useEffect(() => setSelection(null), [resultTab]);
  const columns = resultTab.columns.value;
  const activeCell = selection?.activeCell ?? null;
  const selectedValue: CellValue = activeCell ? resultTab.rows[activeCell.rowIndex]?.[activeCell.columnIndex] ?? null : null;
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
  const addDraftRow = (cells: [number, CellValue][]) => {
    let pending = withNewRow(resultTab.pending.peek());
    const rowIndex = resultTab.rowCount.peek() + pending.newRows.length - 1;
    for (const [columnIndex, cellValue] of cells) pending = withCellValue(pending, resultTab.rows, rowIndex, columnIndex, cellValue);
    resultTab.pending.value = pending;
  };
  return (
    <div class="flex min-h-0 flex-1 flex-col">
      <GridToolbar editorTab={editorTab} resultTab={resultTab} keyType={keyType} selection={selection} onAdd={() => setAdding(true)} />
      <div class="flex min-h-0 flex-1">
        <div class="relative min-w-0 flex-1">
          <Grid
            resultTab={resultTab} scrollMemoryId={resultTab.id} selection={selection} onSelectionChange={setSelection}
            onHeaderSort={noop} onToggleColumnFilter={noop} onGridScroll={noop} filterPopoverColumnIndex={null}
            filtersDisabled plainHeaders
          />
          <RedisRowCountPill editorTab={editorTab} resultTab={resultTab} />
        </div>
        <div class="relative z-10 w-px shrink-0 cursor-col-resize bg-grid-line before:absolute before:-left-1 before:-right-1 before:inset-y-0 hover:bg-accent" onPointerDown={startViewerResize} />
        <div class="shrink-0 overflow-hidden bg-grid-bg" style={{ width: viewerWidth }}>
          <ValueViewer
            hasSelection={activeCell !== null} cellValue={selectedValue}
            columnName={activeCell ? columns[activeCell.columnIndex]?.name ?? "" : ""}
          />
        </div>
      </div>
      {adding && (
        <RedisAddDialog
          keyType={keyType} nextListIndex={resultTab.rowCount.value + resultTab.pending.value.newRows.length}
          onClose={() => setAdding(false)}
          onAdd={(cells) => { addDraftRow(cells); setAdding(false); }}
        />
      )}
    </div>
  );
}

/** `N changes · Preview · Apply · Revert all`; shown only while something is pending. */
function PendingBar({ editorTab }: { editorTab: EditorTab }) {
  const state = redisKeyStateFor(editorTab.id);
  const pendingCount = redisKeyPendingCountReactive(editorTab);
  const editError = state.editError.value;
  if (pendingCount === 0) return editError ? <div class="shrink-0 border-t border-line bg-danger/15 px-3 py-1 font-mono text-[12px] text-danger" data-testid="redis-edit-error">{editError}</div> : null;
  const busy = state.editBusy.value;
  return (
    <div class="shrink-0 border-t border-line bg-bg-2" data-testid="redis-pending-bar">
      <div class="flex h-7 items-center gap-2 px-3">
        <span class="font-medium text-warning" data-testid="redis-pending-count">{`${pendingCount} change${pendingCount === 1 ? "" : "s"}`}</span>
        <span class="text-fg-muted">·</span>
        <button class="btn !py-0" data-testid="redis-preview" disabled={busy} onClick={() => { state.editError.value = ""; redisApplyDialogTabId.value = editorTab.id; }}>Preview</button>
        <span class="text-fg-muted">·</span>
        <button class="btn !py-0 font-medium text-success" data-testid="redis-apply" disabled={busy} onClick={() => void submitRedisKeyEdits(editorTab)}>Apply</button>
        <span class="text-fg-muted">·</span>
        <button class="btn !py-0" data-testid="redis-revert-all" disabled={busy} onClick={() => revertRedisKeyEdits(editorTab)}>Revert all</button>
        {busy && <span class="text-fg-muted">Applying…</span>}
      </div>
      {editError && (
        <div class="whitespace-pre-wrap border-t border-line bg-danger/15 px-3 py-1 font-mono text-[12px] text-danger" data-testid="redis-edit-error">{editError}</div>
      )}
    </div>
  );
}

/**
 * A Redis key tab: header strip (name, type, TTL, size), the value (a panel for strings, the grid for everything else)
 * and the pending-changes bar. Restored tabs start empty with a Load button (nothing runs on startup).
 */
export function RedisKeyPane({ editorTab, active }: { editorTab: EditorTab; active: boolean }) {
  const state = redisKeyStateFor(editorTab.id);
  const status = state.status.value;
  const detail = state.detail.value;
  const resultTab = state.resultTab.value;
  const profile = findProfile(editorTab.profileId);
  return (
    <div class="pane min-h-0 flex-1 flex-col overflow-hidden" style={{ display: active ? "flex" : "none" }} data-testid="redis-key-pane">
      <KeyHeader editorTab={editorTab} detail={detail} />
      {status === "idle" && (
        <div class="flex flex-1 items-center justify-center">
          <button class="btn-primary" data-testid="redis-key-load" onClick={() => void loadRedisKeyTab(editorTab)}>Load</button>
        </div>
      )}
      {status === "loading" && detail === null && <div class="flex flex-1 items-center justify-center text-fg-muted">Loading…</div>}
      {status === "gone" && (
        <div class="flex flex-1 flex-col items-center justify-center gap-1 text-fg-muted" data-testid="redis-key-gone">
          <span>This key no longer exists{profile ? ` on ${profile.name}` : ""} (db{editorTab.database}).</span>
          <span class="text-[12px]">It was deleted or expired. Refresh to check again.</span>
        </div>
      )}
      {status === "error" && (
        <div class="m-3 whitespace-pre-wrap rounded border border-danger/60 bg-danger/15 px-3 py-2 font-mono text-[12px] text-danger" data-testid="redis-key-error">
          {state.error.value}
        </div>
      )}
      {detail !== null && (status === "loaded" || status === "loading") && (
        detail.type === "string"
          ? <RedisStringPanel editorTab={editorTab} />
          : resultTab
            ? <KeyGrid editorTab={editorTab} resultTab={resultTab} keyType={detail.type} />
            : <div class="p-3 text-fg-muted">{`Keys of type "${detail.type}" cannot be shown yet.`}</div>
      )}
      <PendingBar editorTab={editorTab} />
      {redisApplyDialogTabId.value === editorTab.id && <RedisApplyDialog editorTab={editorTab} onClose={() => { redisApplyDialogTabId.value = null; }} />}
    </div>
  );
}
