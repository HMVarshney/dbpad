import { modifierLabel, shiftLabel } from "../../platform";
import { useEffect, useRef } from "preact/hooks";
import { Search, X } from "lucide-preact";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  currentIndexScope, databaseSelections, ensureRedisDatabases, knownDatabaseInfos, knownRedisDatabaseIndexes, loadDatabases,
  openObjectInNewTab, openRedisKey, refreshConnection, revealHit, targetFromHit,
} from "../../state/explorer";
import { loadMoreRedisSearch, redisSearchView, scheduleRedisSearch } from "../../state/redisSearch";
import { defaultRedisDatabaseIndex } from "./redisKeys";
import { RedisKeyBadge } from "./RedisKeyBadge";
import { formatTtlCompact } from "../redis/redisValues";
import { indexScopeKey, visibleDatabases } from "./databaseSelection";
import {
  clearRecentSearches, recentSearchesFor, scheduleSearch, searchDatabaseFor, searchQueryFor, searchView,
  setSearchDatabase, setSearchQuery,
} from "../../state/explorerSearch";
import type { Profile, SearchHit } from "../../types";
import { showContextMenu } from "./ContextMenu";
import { formatAge, highlightMatch } from "./format";
import { KindIcon } from "./KindIcon";
import { objectMenuItems, redisKeyMenuItems } from "./menus";
import { isSelectable } from "./quoting";

const RESULT_ROW_HEIGHT = 26;
let searchInputElement: HTMLInputElement | null = null;

/** Cmd+Shift+F / Cmd+O. */
export function focusExplorerSearch(): void {
  searchInputElement?.focus();
  searchInputElement?.select();
}

/**
 * The selected databases of a connection (the only ones search may cover). Empty until the database list is loaded;
 * with "All databases" it is every database.
 */
function selectedDatabaseNames(profile: Profile): string[] {
  return visibleDatabases(knownDatabaseInfos(profile.id), databaseSelections.value[profile.id]).map((database) => database.name);
}

/**
 * The database a Postgres search is scoped to: the saved one, else the connection's, as long as it is still selected
 * (otherwise the first selected one); ClickHouse searches the selected databases instead (`currentIndexScope`).
 */
export function searchScopeDatabase(profile: Profile): string | undefined {
  if (profile.kind !== "postgres") return undefined;
  const wanted = searchDatabaseFor(profile.id) ?? profile.database;
  const selectedNames = selectedDatabaseNames(profile);
  return selectedNames.length === 0 || selectedNames.includes(wanted) ? wanted : selectedNames[0];
}

/** The Redis database a key search scans: the saved one, else the connection's default index. */
export function redisSearchDatabase(profile: Profile): string {
  return searchDatabaseFor(profile.id) ?? String(defaultRedisDatabaseIndex(profile.database));
}

export function SearchBox({ profile }: { profile: Profile }) {
  const query = searchQueryFor(profile.id);
  const isRedis = profile.kind === "redis";
  const redisDatabase = isRedis ? redisSearchDatabase(profile) : "";
  const scopeDatabase = searchScopeDatabase(profile);
  const indexScope = profile.kind === "clickhouse" ? currentIndexScope(profile.id) : undefined;
  const scopeKey = indexScopeKey(indexScope);
  const databasesLoaded = knownDatabaseInfos(profile.id).length > 0;
  const scopeReady = profile.kind !== "clickhouse" || indexScope !== undefined;

  // A changed selection re-runs the search over exactly the databases selected now (so unticking drops their hits).
  useEffect(() => {
    if (isRedis) scheduleRedisSearch(profile.id, redisDatabase, query);
    else if (scopeReady) scheduleSearch(profile.id, query, scopeDatabase, indexScope);
  }, [profile.id, query, scopeDatabase, scopeReady, scopeKey, isRedis, redisDatabase]);

  useEffect(() => {
    if (query === "") return;
    if (isRedis) void ensureRedisDatabases(profile.id);
    else void loadDatabases(profile.id);
  }, [profile.id, isRedis, query !== "", databasesLoaded]);

  const databaseOptions = selectedDatabaseNames(profile);
  if (scopeDatabase && databaseOptions.length > 0 && !databaseOptions.includes(scopeDatabase)) databaseOptions.unshift(scopeDatabase);

  const clearQuery = () => { setSearchQuery(profile.id, ""); searchInputElement?.focus(); };
  return (
    <div class="flex shrink-0 items-center gap-1 px-2 pb-2 pt-0.5">
      <div class="relative flex min-w-0 flex-1 items-center">
        <Search size={12} class="pointer-events-none absolute left-2 text-fg-muted" />
        <input
          ref={(inputElement) => { searchInputElement = inputElement; }}
          data-testid="explorer-search"
          class="w-full text-ellipsis rounded border border-control bg-field py-1 pl-7 pr-6 text-fg outline-none focus:border-accent focus:ring-1 focus:ring-accent"
          placeholder={`Search ${profile.name}`} title={`Search ${profile.name} (${modifierLabel}${shiftLabel}F)`}
          value={query}
          spellcheck={false}
          autocomplete="off"
          onInput={(inputEvent) => setSearchQuery(profile.id, inputEvent.currentTarget.value)}
          onKeyDown={(keyboardEvent) => {
            if (keyboardEvent.key !== "Escape") return;
            keyboardEvent.stopPropagation();
            setSearchQuery(profile.id, "");
          }}
        />
        {query !== "" && (
          <button
            class="btn absolute right-0.5 !p-0.5" title="Clear search" aria-label="Clear search"
            data-testid="explorer-search-clear" onClick={clearQuery}
          ><X size={12} /></button>
        )}
      </div>
      {isRedis && (
        <select
          data-testid="search-database"
          class="max-w-[40%] rounded border border-control bg-field px-1.5 py-1 text-fg"
          title="Search in database"
          value={redisDatabase}
          onChange={(changeEvent) => setSearchDatabase(profile.id, changeEvent.currentTarget.value)}
        >
          {[...new Set([...knownRedisDatabaseIndexes(profile.id).map(String), redisDatabase])].map((databaseIndex) => (
            <option key={databaseIndex} value={databaseIndex}>{`db${databaseIndex}`}</option>
          ))}
        </select>
      )}
      {profile.kind === "postgres" && (
        <select
          data-testid="search-database"
          class="max-w-[40%] rounded border border-control bg-field px-1.5 py-1 text-fg"
          title="Search in database"
          value={scopeDatabase}
          onChange={(changeEvent) => setSearchDatabase(profile.id, changeEvent.currentTarget.value)}
        >
          {databaseOptions.map((databaseName) => <option key={databaseName} value={databaseName}>{databaseName}</option>)}
        </select>
      )}
    </div>
  );
}

function HighlightedName({ name, query }: { name: string; query: string }) {
  const { before, match, after } = highlightMatch(name, query);
  return (
    <span class="truncate">
      {before}{match && <mark class="rounded-sm bg-accent/40 text-fg">{match}</mark>}{after}
    </span>
  );
}

function SearchStatus({ profile }: { profile: Profile }) {
  const view = searchView.value;
  if (!view || view.profileId !== profile.id) return null;
  const { result } = view;
  const parts: preact.ComponentChild[] = [];
  if (view.status === "error") parts.push(<span class="text-danger">{view.error}</span>);
  else if (!result) parts.push(<span>Searching…</span>);
  if (result) {
    if (result.indexState === "building") {
      const progress = result.progress;
      parts.push(
        <span data-testid="index-building">
          {`Building index… ${progress ? `${progress.databasesDone}/${progress.databasesTotal} databases` : ""}`}
        </span>,
      );
    } else if (result.indexState === "none") {
      parts.push(<span>{`No index yet${result.indexError ? `: ${result.indexError}` : ""}`}</span>);
      parts.push(<button class="text-link hover:underline" onClick={() => { void refreshConnection(profile.id); }}>Refresh</button>);
    } else if (result.indexedAt) {
      parts.push(<span data-testid="indexed-at">{`indexed ${formatAge(result.indexedAt)}`}</span>);
      parts.push(
        <button class="text-link hover:underline" data-testid="index-refresh" onClick={() => { void refreshConnection(profile.id); }}>
          Refresh
        </button>,
      );
    }
    if (result.truncated) parts.push(<span>{`showing top ${result.results.length} — refine`}</span>);
  }
  return (
    <div class="flex shrink-0 flex-wrap items-center gap-x-2 border-b border-line px-2 py-1 text-[11px] text-fg-muted" data-testid="search-status">
      {parts.map((part, partIndex) => <span key={partIndex}>{part}</span>)}
    </div>
  );
}

/** The results area under the search box: object hits (Postgres, ClickHouse) or key hits (Redis). */
export function SearchResults({ profile }: { profile: Profile }) {
  return profile.kind === "redis" ? <RedisSearchResults profile={profile} /> : <ObjectSearchResults profile={profile} />;
}

const LOAD_MORE_LABEL = "Load more…";

/** Redis key search results: one row per key (type badge, TTL), "Load more" at the end while the scan is not finished. */
function RedisSearchResults({ profile }: { profile: Profile }) {
  const view = redisSearchView.value;
  const query = searchQueryFor(profile.id);
  const scrollElementRef = useRef<HTMLDivElement>(null);
  const current = view && view.profileId === profile.id ? view : null;
  const keys = current?.keys ?? [];
  const showLoadMore = current !== null && current.status === "done" && !current.done;
  const rowVirtualizer = useVirtualizer({
    count: keys.length,
    getScrollElement: () => scrollElementRef.current,
    estimateSize: () => RESULT_ROW_HEIGHT,
    overscan: 10,
  });
  if (query.trim() === "") return null;
  return (
    <div class="flex max-h-[45%] min-h-[72px] shrink-0 flex-col border-b border-line" data-testid="search-results">
      <div class="flex shrink-0 flex-wrap items-center gap-x-2 border-b border-line px-2 py-1 text-[11px] text-fg-muted" data-testid="search-status">
        {current?.status === "error" && <span class="text-danger">{current.error}</span>}
        {current?.status === "loading" && <span>Searching…</span>}
        {current?.status === "done" && (
          <span data-testid="redis-search-summary">
            {`${keys.length.toLocaleString("en-US")} ${keys.length === 1 ? "key" : "keys"} in db${current.database} matching ${current.pattern}${current.done ? "" : " so far"}`}
          </span>
        )}
        {current?.status === "done" && current.error && <span class="text-danger">{current.error}</span>}
        {showLoadMore && (
          <button
            class="text-link hover:underline disabled:opacity-60" data-testid="redis-search-load-more" disabled={current.loadingMore}
            onClick={() => { void loadMoreRedisSearch(); }}
          >{current.loadingMore ? "Loading…" : LOAD_MORE_LABEL}</button>
        )}
      </div>
      <div ref={scrollElementRef} class="min-h-0 flex-1 overflow-auto">
        {current?.status === "done" && keys.length === 0 && current.done && <div class="px-3 py-2 text-fg-muted">No matching keys</div>}
        <div style={{ height: rowVirtualizer.getTotalSize(), position: "relative" }}>
          {rowVirtualizer.getVirtualItems().map((virtualRow) => {
            const keyInfo = keys[virtualRow.index];
            const rowStyle = { height: RESULT_ROW_HEIGHT, transform: `translateY(${virtualRow.start}px)` };
            if (!keyInfo) return null;
            return (
              <div
                key={keyInfo.key} data-testid="search-hit" data-name={keyInfo.key} title={`${keyInfo.key}\n${keyInfo.type}`}
                class="absolute left-0 top-0 flex w-full cursor-pointer items-center gap-1.5 whitespace-nowrap px-2 hover:bg-bg-3" style={rowStyle}
                onClick={() => openRedisKey(profile.id, current?.database ?? "0", keyInfo.key)}
                onContextMenu={(mouseEvent) => showContextMenu(mouseEvent, redisKeyMenuItems({
                  profileId: profile.id, database: current?.database ?? "0", key: keyInfo.key, type: keyInfo.type,
                }))}
              >
                <RedisKeyBadge keyType={keyInfo.type} />
                <span class="truncate font-mono text-[12px]">{keyInfo.key}</span>
                {keyInfo.ttlMs >= 0 && <span class="ml-auto shrink-0 pl-2 text-[11px] text-fg-muted">{formatTtlCompact(keyInfo.ttlMs)}</span>}
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}

/** Recently run searches for a connection (cached in localStorage), shown while the search box is empty. */
function RecentSearches({ profile }: { profile: Profile }) {
  const recents = recentSearchesFor(profile.id);
  if (recents.length === 0) return null;
  return (
    <div class="flex max-h-[45%] min-h-[72px] shrink-0 flex-col border-b border-line" data-testid="recent-searches">
      <div class="flex shrink-0 items-center justify-between border-b border-line px-2 py-1 text-[11px] text-fg-muted">
        <span>Recent searches</span>
        <button
          class="text-link hover:underline" data-testid="recent-searches-clear"
          onClick={() => clearRecentSearches(profile.id)}
        >Clear</button>
      </div>
      <div class="min-h-0 flex-1 overflow-auto py-1">
        {recents.map((recentQuery) => (
          <button
            key={recentQuery} data-testid="recent-search-item"
            class="flex w-full items-center gap-1.5 truncate px-2 py-1 text-left hover:bg-bg-3"
            onClick={() => setSearchQuery(profile.id, recentQuery)}
          >
            <Search size={11} class="shrink-0 text-fg-muted" />
            <span class="truncate">{recentQuery}</span>
          </button>
        ))}
      </div>
    </div>
  );
}

/** Flat virtualized list of the current search's hits; selecting one reveals it in the tree without touching the query. */
function ObjectSearchResults({ profile }: { profile: Profile }) {
  const view = searchView.value;
  const query = searchQueryFor(profile.id);
  const scrollElementRef = useRef<HTMLDivElement>(null);
  const hits: SearchHit[] = view && view.profileId === profile.id ? (view.result?.results ?? []) : [];
  const rowVirtualizer = useVirtualizer({
    count: hits.length,
    getScrollElement: () => scrollElementRef.current,
    estimateSize: () => RESULT_ROW_HEIGHT,
    overscan: 10,
  });
  if (query.trim() === "") return <RecentSearches profile={profile} />;

  const finished = view?.status === "done" && view.profileId === profile.id;
  return (
    <div class="flex max-h-[45%] min-h-[72px] shrink-0 flex-col border-b border-line" data-testid="search-results">
      <SearchStatus profile={profile} />
      <div ref={scrollElementRef} class="min-h-0 flex-1 overflow-auto">
        {hits.length === 0 && finished && <div class="px-3 py-2 text-fg-muted">No matches</div>}
        <div style={{ height: rowVirtualizer.getTotalSize(), position: "relative" }}>
          {rowVirtualizer.getVirtualItems().map((virtualRow) => {
            const hit = hits[virtualRow.index];
            if (!hit) return null;
            const location = [hit.database, hit.schema !== hit.database ? hit.schema : ""].filter(Boolean).join(".");
            return (
              <div
                key={`${hit.database}\u001f${hit.schema}\u001f${hit.kind}\u001f${hit.name}\u001f${hit.arguments ?? ""}`}
                data-testid="search-hit"
                data-name={hit.name}
                class="absolute left-0 top-0 flex w-full cursor-pointer items-center gap-1.5 whitespace-nowrap px-2 hover:bg-bg-3"
                style={{ height: RESULT_ROW_HEIGHT, transform: `translateY(${virtualRow.start}px)` }}
                title={`${location ? `${location}.` : ""}${hit.name}${hit.arguments !== undefined ? `(${hit.arguments})` : ""}`}
                onClick={() => { void revealHit(profile.id, hit); }}
                onDblClick={() => {
                  const target = targetFromHit(profile.id, hit);
                  if (isSelectable(target.kind)) openObjectInNewTab(target);
                }}
                onContextMenu={(mouseEvent) => showContextMenu(mouseEvent, objectMenuItems(targetFromHit(profile.id, hit)))}
              >
                <KindIcon kind={hit.kind} />
                <HighlightedName name={hit.name} query={query} />
                {hit.arguments !== undefined && <span class="truncate text-fg-muted">({hit.arguments})</span>}
                <span class="ml-auto shrink-0 truncate pl-2 text-[11px] text-fg-muted">{location}</span>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
