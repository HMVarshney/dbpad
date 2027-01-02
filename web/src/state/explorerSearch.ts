import { signal } from "@preact/signals";
import { searchObjects } from "../api";
import type { IndexScope } from "../components/explorer/databaseSelection";
import type { SearchResult } from "../types";

// ---------- persistence (pure; storage is injected so it can be tested without a browser) ----------

export const SEARCH_STORAGE_KEY = "dbpad.explorerSearch";

export interface KeyValueStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

/** What survives a restart for one connection: the query text and (Postgres) the database it is scoped to. */
export interface PersistedSearch { query: string; database?: string }
export type PersistedSearches = Record<string, PersistedSearch>;

export function loadPersistedSearches(storage: KeyValueStorage): PersistedSearches {
  try {
    const rawText = storage.getItem(SEARCH_STORAGE_KEY);
    if (!rawText) return {};
    const parsed: unknown = JSON.parse(rawText);
    if (!parsed || typeof parsed !== "object") return {};
    const searches: PersistedSearches = {};
    for (const [profileId, entry] of Object.entries(parsed as Record<string, unknown>)) {
      if (!entry || typeof entry !== "object") continue;
      const { query, database } = entry as { query?: unknown; database?: unknown };
      const queryText = typeof query === "string" ? query : "";
      const databaseName = typeof database === "string" && database !== "" ? database : undefined;
      if (queryText === "" && databaseName === undefined) continue;
      searches[profileId] = { query: queryText, ...(databaseName !== undefined ? { database: databaseName } : {}) };
    }
    return searches;
  } catch {
    return {};
  }
}

export function savePersistedSearches(storage: KeyValueStorage, searches: PersistedSearches): void {
  try {
    storage.setItem(SEARCH_STORAGE_KEY, JSON.stringify(searches));
  } catch {
    /* storage full or unavailable: the search simply is not remembered */
  }
}

/** Returns a copy of `searches` with `patch` applied to one connection; empty entries are dropped. */
export function withSearchPatch(
  searches: PersistedSearches, profileId: string, patch: Partial<PersistedSearch>,
): PersistedSearches {
  const merged: PersistedSearch = { ...(searches[profileId] ?? { query: "" }), ...patch };
  const next: PersistedSearches = { ...searches };
  if (merged.query === "" && !merged.database) delete next[profileId];
  else next[profileId] = merged;
  return next;
}

export function withoutSearch(searches: PersistedSearches, profileId: string): PersistedSearches {
  const next = { ...searches };
  delete next[profileId];
  return next;
}

function browserStorage(): KeyValueStorage {
  try {
    if (typeof localStorage !== "undefined") return localStorage;
  } catch {
    /* access denied */
  }
  const memory = new Map<string, string>();
  return { getItem: (key) => memory.get(key) ?? null, setItem: (key, value) => { memory.set(key, value); } };
}

// ---------- state ----------

const storage = browserStorage();
export const persistedSearches = signal<PersistedSearches>(loadPersistedSearches(storage));

function applyPatch(profileId: string, patch: Partial<PersistedSearch>): void {
  persistedSearches.value = withSearchPatch(persistedSearches.peek(), profileId, patch);
  savePersistedSearches(storage, persistedSearches.peek());
}

export function searchQueryFor(profileId: string): string {
  return persistedSearches.value[profileId]?.query ?? "";
}

export function setSearchQuery(profileId: string, query: string): void {
  applyPatch(profileId, { query });
}

export function searchDatabaseFor(profileId: string): string | undefined {
  return persistedSearches.value[profileId]?.database;
}

export function setSearchDatabase(profileId: string, database: string): void {
  if (persistedSearches.peek()[profileId]?.database === database) return;
  applyPatch(profileId, { database });
}

export function forgetSearch(profileId: string): void {
  persistedSearches.value = withoutSearch(persistedSearches.peek(), profileId);
  savePersistedSearches(storage, persistedSearches.peek());
}

// ---------- recent searches (cached per connection) ----------

export const RECENT_SEARCHES_STORAGE_KEY = "dbpad.explorerSearch.recent";
export const MAX_RECENT_SEARCHES = 3;

export type RecentSearches = Record<string, string[]>;

export function loadRecentSearches(storage: KeyValueStorage): RecentSearches {
  try {
    const rawText = storage.getItem(RECENT_SEARCHES_STORAGE_KEY);
    if (!rawText) return {};
    const parsed: unknown = JSON.parse(rawText);
    if (!parsed || typeof parsed !== "object") return {};
    const recents: RecentSearches = {};
    for (const [profileId, entry] of Object.entries(parsed as Record<string, unknown>)) {
      if (!Array.isArray(entry)) continue;
      const queries = entry.filter((query): query is string => typeof query === "string" && query !== "").slice(0, MAX_RECENT_SEARCHES);
      if (queries.length > 0) recents[profileId] = queries;
    }
    return recents;
  } catch {
    return {};
  }
}

export function saveRecentSearches(storage: KeyValueStorage, recents: RecentSearches): void {
  try {
    storage.setItem(RECENT_SEARCHES_STORAGE_KEY, JSON.stringify(recents));
  } catch {
    /* storage full or unavailable: recents are simply not remembered */
  }
}

/** Returns `recents` with `query` moved to the front of `profileId`'s list (case-insensitive dedupe), capped. */
export function withRecentSearch(recents: RecentSearches, profileId: string, query: string): RecentSearches {
  const trimmed = query.trim();
  if (trimmed === "") return recents;
  const lowerTrimmed = trimmed.toLowerCase();
  const existing = recents[profileId] ?? [];
  const deduped = existing.filter((entry) => entry.toLowerCase() !== lowerTrimmed);
  return { ...recents, [profileId]: [trimmed, ...deduped].slice(0, MAX_RECENT_SEARCHES) };
}

export function withoutRecentSearches(recents: RecentSearches, profileId: string): RecentSearches {
  const next = { ...recents };
  delete next[profileId];
  return next;
}

export const recentSearches = signal<RecentSearches>(loadRecentSearches(storage));

export function recentSearchesFor(profileId: string): string[] {
  return recentSearches.value[profileId] ?? [];
}

function recordRecentSearch(profileId: string, query: string): void {
  recentSearches.value = withRecentSearch(recentSearches.peek(), profileId, query);
  saveRecentSearches(storage, recentSearches.peek());
}

export function clearRecentSearches(profileId: string): void {
  recentSearches.value = withoutRecentSearches(recentSearches.peek(), profileId);
  saveRecentSearches(storage, recentSearches.peek());
}

// ---------- running the search ----------

export const SEARCH_DEBOUNCE_MS = 120;
/** While the server builds the index, the same query is asked again at this interval (waiting for a build the user started). */
export const SEARCH_BUILD_POLL_MS = 1000;
/**
 * A query is only added to recent searches after it has been the live query for this long with no further typing
 * (separate from SEARCH_DEBOUNCE_MS, which is kept short so results stay snappy); otherwise every paused keystroke
 * while typing (e.g. "i", "in", "ins") would be saved.
 */
export const RECENT_SEARCH_DEBOUNCE_MS = 3000;

export interface SearchView {
  profileId: string;
  query: string;
  database: string | undefined;
  status: "loading" | "done" | "error";
  result?: SearchResult;
  error?: string;
}

/** The latest search of the selected connection; `null` = no query. */
export const searchView = signal<SearchView | null>(null);

let debounceTimer: ReturnType<typeof setTimeout> | undefined;
let pollTimer: ReturnType<typeof setTimeout> | undefined;
let recentDebounceTimer: ReturnType<typeof setTimeout> | undefined;
let inflight: AbortController | undefined;
let lastRequest: { profileId: string; query: string; database: string | undefined; scope: IndexScope | undefined } | undefined;

function cancelPending(): void {
  clearTimeout(debounceTimer);
  clearTimeout(pollTimer);
  clearTimeout(recentDebounceTimer);
  inflight?.abort();
  inflight = undefined;
}

async function execute(
  profileId: string, query: string, database: string | undefined, scope: IndexScope | undefined,
): Promise<void> {
  const abortController = new AbortController();
  inflight = abortController;
  const previous = searchView.peek();
  const keepPrevious = previous && previous.profileId === profileId ? previous.result : undefined;
  searchView.value = { profileId, query, database, status: "loading", result: keepPrevious };
  try {
    const result = await searchObjects(profileId, query, database, scope, abortController.signal);
    if (abortController.signal.aborted) return;
    searchView.value = { profileId, query, database, status: "done", result };
    if (result.indexState === "building") {
      pollTimer = setTimeout(() => { void execute(profileId, query, database, scope); }, SEARCH_BUILD_POLL_MS);
    }
  } catch (requestError) {
    if (abortController.signal.aborted) return;
    searchView.value = {
      profileId, query, database, status: "error",
      result: keepPrevious, error: requestError instanceof Error ? requestError.message : String(requestError),
    };
  }
}

/**
 * Debounced search; every call aborts the previous request. An empty query clears the results. `scope` is the
 * selected databases of a ClickHouse connection (the server indexes and searches only those); `undefined` for
 * Postgres. A ClickHouse search whose scope is not known yet is not sent: call again once it is.
 */
export function scheduleSearch(
  profileId: string, query: string, database: string | undefined, scope: IndexScope | undefined,
  delayMs: number = SEARCH_DEBOUNCE_MS,
): void {
  cancelPending();
  if (query.trim() === "") {
    lastRequest = undefined;
    searchView.value = null;
    return;
  }
  lastRequest = { profileId, query, database, scope };
  debounceTimer = setTimeout(() => { void execute(profileId, query, database, scope); }, delayMs);
  recentDebounceTimer = setTimeout(() => { recordRecentSearch(profileId, query); }, RECENT_SEARCH_DEBOUNCE_MS);
}

/** Asks the same query again (after an explicit Refresh the index may be building). */
export function rerunSearch(): void {
  if (lastRequest) scheduleSearch(lastRequest.profileId, lastRequest.query, lastRequest.database, lastRequest.scope, 0);
}
