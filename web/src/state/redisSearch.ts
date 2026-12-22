import { signal } from "@preact/signals";
import { fetchRedisKeys } from "../api";
import { globPatternForSearch, mergeRedisKeyPages } from "../components/explorer/redisKeys";
import type { RedisKeyInfo } from "../types";
import { SEARCH_DEBOUNCE_MS } from "./explorerSearch";

/** The key search of a Redis connection: SCAN MATCH over one database, paged with "Load more". */
export interface RedisSearchView {
  profileId: string;
  database: string;
  query: string;
  pattern: string;
  status: "loading" | "done" | "error";
  keys: RedisKeyInfo[];
  cursor: string;
  done: boolean;
  loadingMore: boolean;
  error?: string;
}

/** The latest key search of the selected Redis connection; `null` = no query. */
export const redisSearchView = signal<RedisSearchView | null>(null);

let debounceTimer: ReturnType<typeof setTimeout> | undefined;
let inflight: AbortController | undefined;

function cancelPending(): void {
  clearTimeout(debounceTimer);
  inflight?.abort();
  inflight = undefined;
}

function errorMessage(requestError: unknown): string {
  return requestError instanceof Error ? requestError.message : String(requestError);
}

async function execute(profileId: string, database: string, query: string): Promise<void> {
  const abortController = new AbortController();
  inflight = abortController;
  const pattern = globPatternForSearch(query);
  redisSearchView.value = { profileId, database, query, pattern, status: "loading", keys: [], cursor: "0", done: false, loadingMore: false };
  try {
    const page = await fetchRedisKeys(profileId, database, pattern, "0", abortController.signal);
    if (abortController.signal.aborted) return;
    redisSearchView.value = {
      profileId, database, query, pattern, status: "done", keys: mergeRedisKeyPages([], page.keys),
      cursor: page.cursor, done: page.done, loadingMore: false,
    };
  } catch (requestError) {
    if (abortController.signal.aborted) return;
    redisSearchView.value = {
      profileId, database, query, pattern, status: "error", keys: [], cursor: "0", done: true, loadingMore: false,
      error: errorMessage(requestError),
    };
  }
}

/** Debounced key search; every call aborts the previous request. Blank text clears the results. */
export function scheduleRedisSearch(profileId: string, database: string, query: string, delayMs: number = SEARCH_DEBOUNCE_MS): void {
  cancelPending();
  if (query.trim() === "") {
    redisSearchView.value = null;
    return;
  }
  debounceTimer = setTimeout(() => { void execute(profileId, database, query); }, delayMs);
}

/** "Load more" of the results: continues the scan from the saved cursor. */
export async function loadMoreRedisSearch(): Promise<void> {
  const view = redisSearchView.peek();
  if (!view || view.status !== "done" || view.done || view.loadingMore) return;
  const loadingView: RedisSearchView = { ...view, loadingMore: true, error: undefined };
  redisSearchView.value = loadingView;
  try {
    const page = await fetchRedisKeys(view.profileId, view.database, view.pattern, view.cursor);
    if (redisSearchView.peek() !== loadingView) return; // the query changed meanwhile
    redisSearchView.value = {
      ...view, keys: mergeRedisKeyPages(view.keys, page.keys), cursor: page.cursor, done: page.done, loadingMore: false,
    };
  } catch (requestError) {
    if (redisSearchView.peek() !== loadingView) return;
    redisSearchView.value = { ...view, loadingMore: false, error: errorMessage(requestError) };
  }
}

export function forgetRedisSearch(profileId: string): void {
  if (redisSearchView.peek()?.profileId !== profileId) return;
  cancelPending();
  redisSearchView.value = null;
}
