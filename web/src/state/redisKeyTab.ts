import { signal, type Signal } from "@preact/signals";
import { ApiError, applyRedisEdit, fetchRedisKeyDetail, fetchRedisValue, previewRedisEdit } from "../api";
import { globPatternForSearch } from "../components/explorer/redisKeys";
import { isServerHexValue } from "../components/redis/redisValues";
import type { CellValue, EditTarget, RedisKeyDetail, RedisType, RedisValuePage } from "../types";
import { alertDialog, confirmDialog } from "./dialogs";
import { emptyPendingEdits, pendingChangeCount } from "./edits";
import {
  buildRedisEdits, editableColumnIndexes, redisPendingCount, type PendingTtl, type RedisEditBuild,
} from "./redisEdits";
import {
  createResultTab, findProfile, runtimeFor, tabRemovedListeners, type EditorTab, type ResultTab,
} from "./store";

/** Rows per page of a key's content (the contract's default is 500, the maximum 5,000). */
export const REDIS_VALUE_PAGE_SIZE = 500;
/** The server returns at most the first 1 MiB of a string. */
export const REDIS_STRING_LIMIT_BYTES = 1048576;

export type RedisKeyLoadStatus = "idle" | "loading" | "loaded" | "error" | "gone";

/** Everything one Redis key tab shows and has pending (not persisted: a restored tab starts at "idle" with a Load button). */
export interface RedisKeyTabState {
  status: Signal<RedisKeyLoadStatus>;
  error: Signal<string>;
  detail: Signal<RedisKeyDetail | null>;
  /** hash / list / set / zset / stream: the page as a grid result (its `pending` holds cell edits, removals, additions). */
  resultTab: Signal<ResultTab | null>;
  /** string: the loaded value (the first 1 MiB at most). */
  stringValue: Signal<string | null>;
  stringTruncated: Signal<boolean>;
  /** string: the edited value, undefined while unchanged. */
  stringDraft: Signal<string | undefined>;
  ttlDraft: Signal<PendingTtl | undefined>;
  /** Cursor of the next page; undefined = everything is loaded. */
  next: Signal<string | undefined>;
  loadingMore: Signal<boolean>;
  /** The MATCH text that produced the loaded page (hash / set). */
  filter: Signal<string>;
  editBusy: Signal<boolean>;
  editError: Signal<string>;
}

const keyTabStates = new Map<string, RedisKeyTabState>();

export function redisKeyStateFor(tabId: string): RedisKeyTabState {
  let state = keyTabStates.get(tabId);
  if (!state) {
    state = {
      status: signal<RedisKeyLoadStatus>("idle"), error: signal(""), detail: signal<RedisKeyDetail | null>(null),
      resultTab: signal<ResultTab | null>(null), stringValue: signal<string | null>(null), stringTruncated: signal(false),
      stringDraft: signal<string | undefined>(undefined), ttlDraft: signal<PendingTtl | undefined>(undefined),
      next: signal<string | undefined>(undefined), loadingMore: signal(false), filter: signal(""),
      editBusy: signal(false), editError: signal(""),
    };
    keyTabStates.set(tabId, state);
  }
  return state;
}

tabRemovedListeners.push((tabId) => { keyTabStates.delete(tabId); });

/** The tab whose preview/apply dialog is open. */
export const redisApplyDialogTabId = signal<string | null>(null);

export function isReadOnlyRedisTab(editorTab: EditorTab): boolean {
  return findProfile(editorTab.profileId)?.readOnly === true;
}

export function redisKeyPendingCount(editorTab: EditorTab): number {
  const state = keyTabStates.get(editorTab.id);
  if (!state) return 0;
  const resultTab = state.resultTab.peek();
  return pendingChangeCount(resultTab?.pending.peek() ?? emptyPendingEdits())
    + (state.stringDraft.peek() !== undefined ? 1 : 0) + (state.ttlDraft.peek() ? 1 : 0);
}

/** Reactive version for components. */
export function redisKeyPendingCountReactive(editorTab: EditorTab): number {
  const state = redisKeyStateFor(editorTab.id);
  const resultTab = state.resultTab.value;
  return redisPendingCount({
    pending: resultTab?.pending.value ?? emptyPendingEdits(), stringDraft: state.stringDraft.value, ttl: state.ttlDraft.value,
  });
}

function messageOf(requestError: unknown): string {
  return requestError instanceof Error ? requestError.message : String(requestError);
}

/** Grid editing target of a key's page: only the value (hash, list) or the score (zset) column is editable in place. */
function editTargetFor(keyType: RedisType, readOnly: boolean, valueColumnName: string | undefined): EditTarget {
  if (readOnly) return { editable: false, reason: "read-only connection" };
  const editableColumns = editableColumnIndexes(keyType);
  const columnNames: Record<number, string> = {};
  for (const columnIndex of editableColumns) columnNames[columnIndex] = valueColumnName ?? "value";
  return { editable: true, columnNames };
}

/** Appends rows of a page, skipping ones already loaded (SCAN-family commands may repeat an element). */
export function mergeValueRows(loadedRows: readonly CellValue[][], pageRows: readonly CellValue[][], keyType: RedisType): CellValue[][] {
  if (keyType === "list") return [...loadedRows, ...pageRows];
  const seenIdentities = new Set(loadedRows.map((row) => String(row[0])));
  const merged = [...loadedRows];
  for (const row of pageRows) {
    const identity = String(row[0]);
    if (seenIdentities.has(identity)) continue;
    seenIdentities.add(identity);
    merged.push(row);
  }
  return merged;
}

function buildGridResult(
  editorTab: EditorTab, keyType: RedisType, page: RedisValuePage, previousWidths: number[] | undefined,
): ResultTab {
  const resultTab = createResultTab("", 0, previousWidths ? { columnWidths: previousWidths } : {});
  const rows = mergeValueRows([], page.rows, keyType);
  resultTab.columns.value = page.columns;
  resultTab.rows.push(...rows);
  resultTab.rowCount.value = rows.length;
  resultTab.state.value = "done";
  resultTab.summary.value = {
    hasResultSet: true, rowsReturned: rows.length, rowsAffected: 0, truncated: page.next !== undefined, durationMs: 0, inTransaction: false,
  };
  resultTab.editTarget.value = editTargetFor(keyType, isReadOnlyRedisTab(editorTab), page.columns[editableColumnIndexes(keyType)[0]]?.name);
  return resultTab;
}

function resetPending(state: RedisKeyTabState): void {
  state.stringDraft.value = undefined;
  state.ttlDraft.value = undefined;
  state.editError.value = "";
}

export interface LoadOptions {
  /** MATCH text (hash / set); omitted = keep the tab's current filter. */
  filter?: string;
}

/** Loads (or reloads) the key: its details, then the first page of its content. Pending edits are replaced. */
export async function loadRedisKeyTab(editorTab: EditorTab, options: LoadOptions = {}): Promise<void> {
  const keyName = editorTab.redisKey?.key;
  const state = redisKeyStateFor(editorTab.id);
  if (keyName === undefined || state.status.peek() === "loading") return;
  const filter = options.filter ?? state.filter.peek();
  state.status.value = "loading";
  state.error.value = "";
  try {
    const detail = await fetchRedisKeyDetail(editorTab.profileId, editorTab.database, keyName);
    const keyType = detail.type;
    const usesFilter = (keyType === "hash" || keyType === "set") && filter.trim() !== "";
    const page = await fetchRedisValue(editorTab.profileId, {
      db: editorTab.database, key: keyName, count: REDIS_VALUE_PAGE_SIZE,
      match: usesFilter ? globPatternForSearch(filter) : undefined,
    });
    const tabRuntime = runtimeFor(editorTab.id);
    const previousWidths = state.resultTab.peek()?.columnWidths.peek();
    state.detail.value = detail;
    state.filter.value = filter;
    resetPending(state);
    state.next.value = page.next;
    if (keyType === "string") {
      const firstCell = page.rows[0]?.[0];
      state.stringValue.value = typeof firstCell === "string" ? firstCell : firstCell === null || firstCell === undefined ? "" : String(firstCell);
      state.stringTruncated.value = page.truncated === true;
      state.resultTab.value = null;
      tabRuntime.resultTabs.value = [];
    } else {
      state.stringValue.value = null;
      state.stringTruncated.value = false;
      const resultTab = buildGridResult(editorTab, keyType, page, previousWidths?.length === page.columns.length ? previousWidths : undefined);
      state.resultTab.value = resultTab;
      tabRuntime.resultTabs.value = [resultTab];
      tabRuntime.activeResultId.value = resultTab.id;
    }
    state.status.value = "loaded";
  } catch (requestError) {
    if (requestError instanceof ApiError && requestError.status === 404) {
      state.status.value = "gone";
      state.detail.value = null;
      state.resultTab.value = null;
      runtimeFor(editorTab.id).resultTabs.value = [];
    } else {
      state.error.value = messageOf(requestError);
      state.status.value = "error";
    }
  }
}

/** "Load more": appends the next page to the grid. */
export async function loadMoreRedisValue(editorTab: EditorTab): Promise<void> {
  const state = redisKeyStateFor(editorTab.id);
  const resultTab = state.resultTab.peek();
  const cursor = state.next.peek();
  const keyName = editorTab.redisKey?.key;
  const keyType = state.detail.peek()?.type;
  if (!resultTab || cursor === undefined || keyName === undefined || keyType === undefined || state.loadingMore.peek()) return;
  state.loadingMore.value = true;
  try {
    const filter = state.filter.peek();
    const usesFilter = (keyType === "hash" || keyType === "set") && filter.trim() !== "";
    const page = await fetchRedisValue(editorTab.profileId, {
      db: editorTab.database, key: keyName, cursor, count: REDIS_VALUE_PAGE_SIZE, match: usesFilter ? globPatternForSearch(filter) : undefined,
    });
    const merged = mergeValueRows(resultTab.rows, page.rows, keyType);
    resultTab.rows.push(...merged.slice(resultTab.rows.length));
    resultTab.rowCount.value = resultTab.rows.length;
    state.next.value = page.next;
    resultTab.summary.value = { ...(resultTab.summary.peek() as NonNullable<ResultTab["summary"]["value"]>), truncated: page.next !== undefined, rowsReturned: resultTab.rows.length };
  } catch (requestError) {
    state.editError.value = `Could not load more: ${messageOf(requestError)}`;
  } finally {
    state.loadingMore.value = false;
  }
}

/** Asks before throwing pending edits away; true when it is fine to continue. */
async function confirmDiscard(editorTab: EditorTab): Promise<boolean> {
  const pendingCount = redisKeyPendingCount(editorTab);
  if (pendingCount === 0) return true;
  return confirmDialog({
    title: "Discard pending changes",
    message: `Discard ${pendingCount} pending change${pendingCount === 1 ? "" : "s"}?`,
    confirmLabel: "Discard",
    destructive: true,
  });
}

/** The header's Refresh button: reloads the key (after the user agrees to drop pending edits). */
export async function refreshRedisKeyTab(editorTab: EditorTab): Promise<void> {
  if (!(await confirmDiscard(editorTab))) return;
  await loadRedisKeyTab(editorTab);
}

/** Applies a MATCH filter (hash / set) and reloads from the first page. */
export async function filterRedisKeyTab(editorTab: EditorTab, filterText: string): Promise<void> {
  if (filterText === redisKeyStateFor(editorTab.id).filter.peek()) return;
  if (!(await confirmDiscard(editorTab))) return;
  await loadRedisKeyTab(editorTab, { filter: filterText });
}

export function revertRedisKeyEdits(editorTab: EditorTab): void {
  const state = redisKeyStateFor(editorTab.id);
  const resultTab = state.resultTab.peek();
  if (resultTab) resultTab.pending.value = emptyPendingEdits();
  resetPending(state);
}

/** The edits of everything pending in the tab, in the order they are sent. */
export function pendingRedisEdits(editorTab: EditorTab): RedisEditBuild {
  const state = redisKeyStateFor(editorTab.id);
  const resultTab = state.resultTab.peek();
  return buildRedisEdits({
    keyType: state.detail.peek()?.type ?? "none",
    columns: resultTab?.columns.peek() ?? [],
    rows: resultTab?.rows ?? [],
    pending: resultTab?.pending.peek() ?? emptyPendingEdits(),
    stringDraft: state.stringDraft.peek(),
    ttl: state.ttlDraft.peek(),
  });
}

/** A string value that can be edited as text: not cut at 1 MiB and not the server's `\x…` hex form of binary data. */
export function stringIsEditable(state: RedisKeyTabState): boolean {
  const value = state.stringValue.value;
  return value !== null && !state.stringTruncated.value && !isServerHexValue(value);
}

function editRequestFor(editorTab: EditorTab, confirmKey?: string) {
  const state = redisKeyStateFor(editorTab.id);
  const { edits, problems } = pendingRedisEdits(editorTab);
  if (problems.length > 0) throw new Error(problems.join("\n"));
  return {
    db: editorTab.database, key: editorTab.redisKey?.key ?? "", keyType: state.detail.peek()?.type ?? "", edits,
    ...(confirmKey !== undefined ? { confirmKey } : {}),
  };
}

/** The commands the server would run (display only). Rejects with the problem text when an edit cannot be sent. */
export function previewRedisKeyEdits(editorTab: EditorTab): Promise<string[]> {
  try {
    return previewRedisEdit(editorTab.profileId, editRequestFor(editorTab));
  } catch (problem) {
    return Promise.reject(problem);
  }
}

export type CommitOutcome =
  | { status: "applied" }
  | { status: "confirm-required"; message: string }
  | { status: "type-changed" }
  | { status: "failed"; message: string };

/** Applies the pending edits in one MULTI/EXEC; on success the key is reloaded. `confirmKey` answers a prod 428. */
export async function commitRedisKeyEdits(editorTab: EditorTab, confirmKey?: string): Promise<CommitOutcome> {
  const state = redisKeyStateFor(editorTab.id);
  if (state.editBusy.peek()) return { status: "failed", message: "Another change is being applied." };
  state.editBusy.value = true;
  state.editError.value = "";
  try {
    await applyRedisEdit(editorTab.profileId, editRequestFor(editorTab, confirmKey));
  } catch (requestError) {
    state.editBusy.value = false;
    if (requestError instanceof ApiError && requestError.status === 428) {
      return { status: "confirm-required", message: requestError.message };
    }
    if (requestError instanceof ApiError && requestError.status === 409) {
      revertRedisKeyEdits(editorTab);
      await alertDialog({
        title: "The key changed type",
        message: `${editorTab.redisKey?.key ?? "The key"} is no longer a ${state.detail.peek()?.type ?? "key of this type"}. Your pending changes were dropped and the key is reloaded.`,
      });
      await loadRedisKeyTab(editorTab);
      return { status: "type-changed" };
    }
    const message = messageOf(requestError);
    state.editError.value = message;
    return { status: "failed", message };
  }
  state.editBusy.value = false;
  revertRedisKeyEdits(editorTab);
  await loadRedisKeyTab(editorTab);
  return { status: "applied" };
}

/** Prod connections always go through the dialog (the key name is typed there); others apply straight away. */
export async function submitRedisKeyEdits(editorTab: EditorTab): Promise<void> {
  const profile = findProfile(editorTab.profileId);
  if (profile?.prod === true) {
    redisKeyStateFor(editorTab.id).editError.value = "";
    redisApplyDialogTabId.value = editorTab.id;
    return;
  }
  const outcome = await commitRedisKeyEdits(editorTab);
  if (outcome.status === "confirm-required") redisApplyDialogTabId.value = editorTab.id;
}
