import { computed, effect, signal } from "@preact/signals";
import {
  ALL_OBJECTS_LIMIT, ApiError, applyRedisEdit, describeFiles, describeObject, fetchDatabases, fetchFiles, refreshFiles, fetchDefinition, fetchObjects, fetchProfilePassword, fetchRedisDatabases,
  fetchRedisKeys, setClipboard,
  fetchSchemas, OBJECTS_LIMIT, refreshIndex, refreshListing, searchObjects,
} from "../api";
import {
  connectionKey, consolesRootKey, databaseKey, fileKey, flattenConsoles, flattenExplorer, groupIdForKind, groupKey, GLOBAL_FUNCTIONS_GROUP_ID,
  objectKey, primaryNode, schemaKey, type ExplorerDataReader, type ExplorerRow, type FileListing, type Loadable, type ReloadTarget,
} from "../components/explorer/flatten";
import { isDescribable, isSelectable, qualifiedName } from "../components/explorer/quoting";
import { defaultRedisDatabaseIndex, mergeRedisKeyPages, redisDatabaseEntries, type RedisKeyListing } from "../components/explorer/redisKeys";
import type { SqlDialect } from "../components/columnFilters";
import {
  indexScopeOf, loadDatabaseSelections, newTabDatabase, selectedDatabaseNames, saveDatabaseSelections, visibleDatabases, withSelection,
  withoutDatabaseSelection, type DatabaseSelection, type DatabaseSelections, type IndexScope, type SelectionStorage,
} from "../components/explorer/databaseSelection";
import type {
  ConsoleInfo, DatabaseInfo, DatabasesResult, DescribedColumn, FileDescription, ObjectDescription, ObjectKind, ObjectRef, ObjectsResult, Profile, RedisDatabasesResult, RedisType,
  SchemaObject, SchemasResult, SearchHit,
} from "../types";
import { editorViewFor } from "./editorRegistry";
import { buildConnectionUrl } from "../components/connectionUrl";
import { alertDialog, confirmDialog, typedConfirmDialog } from "./dialogs";
import { forgetSearch, rerunSearch, setSearchDatabase } from "./explorerSearch";
import { forgetForeignKeys } from "./foreignKeys";
import { runTableTab } from "./runner";
import { activeTabId, editorTabs, findProfile, openRedisKeyTab, openTab, openTableTab, profiles } from "./store";
import { quoteIdentifier } from "../components/columnFilters";
import { loadRedisKeyTab } from "./redisKeyTab";
import { forgetRedisSearch } from "./redisSearch";
import { consoleLists, forgetConsoleList, loadConsoleList, openSavedConsole, startNewConsole } from "./consoles";

// ---------- data cache (client-side; the server has its own persisted cache) ----------

interface DataEntry {
  state: Loadable<unknown>;
  profileId: string;
  /** The tree node that shows this data; refresh re-fetches it only while that node is expanded. */
  nodeKey: string;
  refetch: () => Promise<void>;
  promise: Promise<void>;
  failedAt?: number;
}

const entries = signal<ReadonlyMap<string, DataEntry>>(new Map());

const dataKey = (...parts: string[]): string => parts.join("\u001f");
const databasesDataKey = (profileId: string): string => dataKey("D", profileId);
const schemasDataKey = (profileId: string, database: string): string => dataKey("S", profileId, database);
const objectsDataKey = (profileId: string, database: string, schema: string): string => dataKey("O", profileId, database, schema);
const descriptionDataKey = (identityKey: string): string => dataKey("E", identityKey);
const redisDatabasesDataKey = (profileId: string): string => dataKey("RD", profileId);
const redisKeysDataKey = (profileId: string, database: string): string => dataKey("RK", profileId, database);
const filesDataKey = (profileId: string, folder: string): string => dataKey("F", profileId, folder);
const fileDescriptionDataKey = (profileId: string, path: string): string => dataKey("FD", profileId, path);

function setEntry(key: string, entry: DataEntry): void {
  const next = new Map(entries.peek());
  next.set(key, entry);
  entries.value = next;
}

function dropEntry(key: string): void {
  const next = new Map(entries.peek());
  next.delete(key);
  entries.value = next;
}

/**
 * Fetches `fetcher` into the cache. An existing loaded/loading entry is reused unless `force` (explicit refresh);
 * a failed entry is only retried by an explicit retry (force).
 */
function load<Value>(
  key: string, profileId: string, nodeKey: string, fetcher: () => Promise<Value>, force = false,
): Promise<void> {
  const existing = entries.peek().get(key);
  if (existing && !force) return existing.promise;
  const keepOldValue = existing?.state.status === "loaded";
  const refetch = () => load(key, profileId, nodeKey, fetcher, true);
  const promise = fetcher().then(
    (value) => {
      if (entries.peek().get(key)?.promise !== promise) return;
      setEntry(key, { state: { status: "loaded", value }, profileId, nodeKey, refetch, promise });
    },
    (requestError: unknown) => {
      if (entries.peek().get(key)?.promise !== promise) return;
      setEntry(key, {
        state: { status: "error", message: requestError instanceof Error ? requestError.message : String(requestError) },
        profileId, nodeKey, refetch, promise, failedAt: Date.now(),
      });
    },
  );
  setEntry(key, {
    state: keepOldValue && existing ? existing.state : { status: "loading" }, profileId, nodeKey, refetch, promise,
  });
  return promise;
}

/** Typing asks for names again after a failure, but an unreachable server at most this often. */
const COMPLETION_RETRY_MS = 5000;

function shouldRetry(key: string): boolean {
  const failedAt = entries.peek().get(key)?.failedAt;
  return failedAt !== undefined && Date.now() - failedAt >= COMPLETION_RETRY_MS;
}

function stateOf<Value>(key: string): Loadable<Value> | undefined {
  return entries.value.get(key)?.state as Loadable<Value> | undefined;
}

const dataReader: ExplorerDataReader = {
  databases: (profileId) => stateOf(databasesDataKey(profileId)),
  schemas: (profileId, database) => stateOf(schemasDataKey(profileId, database)),
  objects: (profileId, database, schema) => stateOf(objectsDataKey(profileId, database, schema)),
  description: (identityKey) => stateOf(descriptionDataKey(identityKey)),
  consoles: (profileId) => consoleLists.value.get(profileId),
  redisDatabases: (profileId) => stateOf(redisDatabasesDataKey(profileId)),
  redisKeys: (profileId, database) => stateOf(redisKeysDataKey(profileId, database)),
  files: (profileId, folder) => stateOf(filesDataKey(profileId, folder)),
  fileDescription: (profileId, path) => stateOf(fileDescriptionDataKey(profileId, path)),
};

function profileDialect(profile: Profile | undefined): SqlDialect {
  return profile?.kind === "clickhouse" ? "clickhouse" : "postgres";
}

// ---------- loading data for nodes ----------

export function ensureDatabases(profileId: string, force = false): Promise<void> {
  return load(databasesDataKey(profileId), profileId, connectionKey(profileId), () => fetchDatabases(profileId), force);
}

function ensureSchemas(profileId: string, database: string, force = false): Promise<void> {
  return load(schemasDataKey(profileId, database), profileId, databaseKey(profileId, database), () => fetchSchemas(profileId, database), force);
}

function ensureObjects(profileId: string, database: string, schema: string, force = false, limit?: number): Promise<void> {
  const kind = findProfile(profileId)?.kind;
  const nodeKey = kind === "clickhouse" ? databaseKey(profileId, database) : schemaKey(profileId, database, schema);
  return load(objectsDataKey(profileId, database, schema), profileId, nodeKey, () => fetchObjects(profileId, database, schema, limit), force);
}

function ensureDescription(profileId: string, database: string, schema: string, object: SchemaObject, force = false): Promise<void> {
  const identityKey = objectKey(profileId, database, schema, object);
  const objectRef: ObjectRef = { database, schema, kind: object.kind, name: object.name, arguments: object.arguments };
  return load(descriptionDataKey(identityKey), profileId, identityKey, () => describeObject(profileId, objectRef), force);
}

/** Database names for completion. */
export async function cachedDatabaseNames(profileId: string): Promise<string[]> {
  await ensureDatabases(profileId, shouldRetry(databasesDataKey(profileId)));
  return knownDatabaseInfos(profileId).map((info) => info.name);
}

/** Names of a Postgres database's schemas; empty when they could not be read. */
export async function cachedSchemaNames(profileId: string, database: string): Promise<string[]> {
  await ensureSchemas(profileId, database, shouldRetry(schemasDataKey(profileId, database)));
  const state = entries.peek().get(schemasDataKey(profileId, database))?.state as Loadable<SchemasResult> | undefined;
  return state?.status === "loaded" ? state.value.schemas.map((schema) => schema.name) : [];
}

/** Columns of one object (ClickHouse: `schema` is the database); empty when they could not be read. */
export async function cachedColumns(profileId: string, database: string, schema: string, object: SchemaObject): Promise<DescribedColumn[]> {
  await ensureDescription(
    profileId, database, schema, object, shouldRetry(descriptionDataKey(objectKey(profileId, database, schema, object))),
  );
  const state = entries.peek().get(descriptionDataKey(objectKey(profileId, database, schema, object)))?.state as Loadable<ObjectDescription> | undefined;
  return state?.status === "loaded" ? state.value.columns : [];
}

/** Objects of one schema (ClickHouse: database, `schema` ""); a listing cut at its limit is searched for `prefix` instead. */
export async function objectsForCompletion(
  profileId: string, database: string, schema: string, prefix: string, isStale: () => boolean,
): Promise<{ objects: SchemaObject[]; complete: boolean }> {
  await ensureObjects(profileId, database, schema, shouldRetry(objectsDataKey(profileId, database, schema)));
  const state = entries.peek().get(objectsDataKey(profileId, database, schema))?.state as Loadable<ObjectsResult> | undefined;
  if (state?.status !== "loaded") return { objects: [], complete: false };
  // a very long list is searched on the server too: building that many suggestions is slow
  const isLong = state.value.truncated || state.value.schemas.some((node) => node.objects.length > OBJECTS_LIMIT);
  if (isLong && prefix) {
    const scope = schema ? undefined : { all: false, names: [database] };
    const search = () => searchObjects(profileId, `${schema || database}.${prefix}`, database, scope, new AbortController().signal).catch(() => undefined);
    let found = await search();
    // the first search of a ClickHouse database builds its name index
    for (let attempt = 0; attempt < 10 && found?.indexState === "building" && found.results.length === 0 && !isStale(); attempt++) {
      await new Promise((resolve) => setTimeout(resolve, 300));
      found = await search();
    }
    return { objects: found?.results.filter((hit) => hit.schema === (schema || database)) ?? [], complete: false };
  }
  return { objects: state.value.schemas.flatMap((node) => (node.global ? [] : node.objects)), complete: !state.value.truncated };
}

// ---------- Redis data (databases with key counts; the keys of an expanded database, page by page) ----------

export function ensureRedisDatabases(profileId: string, force = false): Promise<void> {
  return load(redisDatabasesDataKey(profileId), profileId, connectionKey(profileId), () => fetchRedisDatabases(profileId), force);
}

/** Loads the first page of a database's keys (cursor 0); `force` = the Refresh action. */
export function ensureRedisKeys(profileId: string, database: string, force = false): Promise<void> {
  return load<RedisKeyListing>(redisKeysDataKey(profileId, database), profileId, databaseKey(profileId, database), async () => {
    const page = await fetchRedisKeys(profileId, database, "", "0");
    return { keys: mergeRedisKeyPages([], page.keys), cursor: page.cursor, done: page.done };
  }, force);
}

function replaceRedisListing(key: string, listing: RedisKeyListing): void {
  const entry = entries.peek().get(key);
  if (entry) setEntry(key, { ...entry, state: { status: "loaded", value: listing } });
}

/** The "Load more" row: continues the scan from the saved cursor and appends the page (never refreshes what is shown). */
export async function loadMoreRedisKeys(profileId: string, database: string): Promise<void> {
  const key = redisKeysDataKey(profileId, database);
  const state = entries.peek().get(key)?.state;
  if (state?.status !== "loaded") return;
  const listing = state.value as RedisKeyListing;
  if (listing.done || listing.more?.status === "loading") return;
  const loadingListing: RedisKeyListing = { ...listing, more: { status: "loading" } };
  replaceRedisListing(key, loadingListing);
  // a Refresh (or another load) replaces the listing: a page that arrives for the old one is dropped
  const isStillCurrent = () => {
    const current = entries.peek().get(key)?.state;
    return current?.status === "loaded" && current.value === loadingListing;
  };
  try {
    const page = await fetchRedisKeys(profileId, database, "", listing.cursor);
    if (!isStillCurrent()) return;
    replaceRedisListing(key, { keys: mergeRedisKeyPages(listing.keys, page.keys), cursor: page.cursor, done: page.done });
  } catch (requestError) {
    if (!isStillCurrent()) return;
    replaceRedisListing(key, {
      ...listing, more: { status: "error", message: requestError instanceof Error ? requestError.message : String(requestError) },
    });
  }
}

/** Removes a deleted key from the loaded listing (and lowers the database's key count) without asking the server again. */
function forgetRedisKey(profileId: string, database: string, keyName: string): void {
  const key = redisKeysDataKey(profileId, database);
  const state = entries.peek().get(key)?.state;
  if (state?.status === "loaded") {
    const listing = state.value as RedisKeyListing;
    replaceRedisListing(key, { ...listing, keys: listing.keys.filter((keyInfo) => keyInfo.key !== keyName) });
  }
  const databasesKey = redisDatabasesDataKey(profileId);
  const databasesEntry = entries.peek().get(databasesKey);
  if (databasesEntry?.state.status === "loaded") {
    const databases = databasesEntry.state.value as RedisDatabasesResult;
    setEntry(databasesKey, {
      ...databasesEntry,
      state: {
        status: "loaded",
        value: {
          ...databases,
          databases: databases.databases.map((redisDatabase) => (
            String(redisDatabase.index) === database ? { ...redisDatabase, keys: Math.max(0, redisDatabase.keys - 1) } : redisDatabase
          )),
        },
      },
    });
  }
}

// ---------- S3 data (a folder's entries, page by page; a table file's columns) ----------

function folderNodeKey(profileId: string, folder: string): string {
  return folder === "" ? connectionKey(profileId) : fileKey(profileId, folder);
}

export function ensureFiles(profileId: string, folder: string, force = false): Promise<void> {
  return load<FileListing>(filesDataKey(profileId, folder), profileId, folderNodeKey(profileId, folder), async () => {
    const page = await fetchFiles(profileId, folder);
    return { entries: page.entries, nextToken: page.nextToken };
  }, force);
}

function ensureFileDescription(profileId: string, path: string, force = false): Promise<void> {
  return load<FileDescription>(fileDescriptionDataKey(profileId, path), profileId, fileKey(profileId, path), () => describeFiles(profileId, path), force);
}

/** The "Load more" row of a folder with more than one page of entries. */
export async function loadMoreFiles(profileId: string, folder: string): Promise<void> {
  const key = filesDataKey(profileId, folder);
  const entry = entries.peek().get(key);
  if (entry?.state.status !== "loaded") return;
  const listing = entry.state.value as FileListing;
  if (!listing.nextToken || listing.more?.status === "loading") return;
  const replace = (next: FileListing) => {
    const current = entries.peek().get(key);
    if (current) setEntry(key, { ...current, state: { status: "loaded", value: next } });
  };
  const loadingListing: FileListing = { ...listing, more: { status: "loading" } };
  replace(loadingListing);
  // a refresh replaces the listing: a page that arrives for the old one is dropped
  const isStillCurrent = () => {
    const current = entries.peek().get(key)?.state;
    return current?.status === "loaded" && current.value === loadingListing;
  };
  try {
    const page = await fetchFiles(profileId, folder, listing.nextToken);
    if (isStillCurrent()) replace({ entries: [...listing.entries, ...page.entries], nextToken: page.nextToken });
  } catch (requestError) {
    if (isStillCurrent()) replace({ ...listing, more: { status: "error", message: requestError instanceof Error ? requestError.message : String(requestError) } });
  }
}

/** Retries one failed node (the inline "retry" link). */
export function reloadTarget(target: ReloadTarget): Promise<void> {
  switch (target.type) {
    case "databases": return ensureDatabases(target.profileId, true);
    case "consoles": return loadConsoleList(target.profileId);
    case "redisDatabases": return ensureRedisDatabases(target.profileId, true);
    case "redisKeys": return ensureRedisKeys(target.profileId, target.database, true);
    case "files": return ensureFiles(target.profileId, target.folder, true);
    case "fileDescription": return ensureFileDescription(target.profileId, target.path, true);
    case "schemas": return ensureSchemas(target.profileId, target.database, true);
    case "allObjects": return ensureObjects(target.profileId, target.database, target.schema, true, ALL_OBJECTS_LIMIT);
    case "objects": return ensureObjects(target.profileId, target.database, target.schema, true);
    case "description": return ensureDescription(target.profileId, target.database, target.schema, target.object, true);
  }
}

// ---------- expansion, selection ----------

// The open/closed state of the tree is saved (localStorage) and restored on the next launch. Restored nodes load
// their children the same way a click would (cached listings first; never a refresh).
const EXPANDED_STORAGE_KEY = "dbpad.explorer.expanded";
const MAX_SAVED_EXPANDED_KEYS = 5000;
const expandedStorage = selectionStorage();

function loadExpandedKeys(): Set<string> {
  try {
    const saved: unknown = JSON.parse(expandedStorage.getItem(EXPANDED_STORAGE_KEY) ?? "[]");
    return new Set(Array.isArray(saved) ? saved.filter((key): key is string => typeof key === "string") : []);
  } catch {
    return new Set();
  }
}

export const expandedKeys = signal<ReadonlySet<string>>(loadExpandedKeys());
/** Restored keys whose children have not been loaded yet in this session (see the effect below `explorerRows`). */
const restoredKeysToLoad = new Set<string>(expandedKeys.peek());
effect(() => {
  const keysToSave = [...expandedKeys.value].slice(-MAX_SAVED_EXPANDED_KEYS);
  try { expandedStorage.setItem(EXPANDED_STORAGE_KEY, JSON.stringify(keysToSave)); } catch { /* not remembered */ }
});
export const selectedKey = signal<string | null>(null);

const SELECTED_PROFILE_STORAGE_KEY = "dbpad.explorerProfile";
function readSelectedProfileId(): string | null {
  try { return localStorage.getItem(SELECTED_PROFILE_STORAGE_KEY); } catch { return null; }
}
const selectedProfileIdSignal = signal<string | null>(readSelectedProfileId());

/** The connection the explorer's search and refresh button act on: the last one clicked, else the active tab's, else the first. */
export const selectedProfile = computed<Profile | undefined>(() => {
  const available = profiles.value;
  const explicit = available.find((profile) => profile.id === selectedProfileIdSignal.value);
  if (explicit) return explicit;
  const activeTabProfileId = editorTabs.value.find((editorTab) => editorTab.id === activeTabId.value)?.profileId;
  return available.find((profile) => profile.id === activeTabProfileId) ?? available[0];
});

export function selectProfile(profileId: string): void {
  selectedProfileIdSignal.value = profileId;
  try { localStorage.setItem(SELECTED_PROFILE_STORAGE_KEY, profileId); } catch { /* not remembered */ }
}

// ---------- which databases a connection shows (persisted per connection id) ----------

function selectionStorage(): SelectionStorage {
  try {
    if (typeof localStorage !== "undefined") return localStorage;
  } catch { /* access denied */ }
  const memory = new Map<string, string>();
  return { getItem: (key) => memory.get(key) ?? null, setItem: (key, value) => { memory.set(key, value); } };
}

const databaseSelectionStorage = selectionStorage();
export const databaseSelections = signal<DatabaseSelections>(loadDatabaseSelections(databaseSelectionStorage));

function commitDatabaseSelections(next: DatabaseSelections): void {
  if (next === databaseSelections.peek()) return;
  databaseSelections.value = next;
  saveDatabaseSelections(databaseSelectionStorage, next);
}

export function applyDatabaseSelection(profileId: string, selection: DatabaseSelection): void {
  commitDatabaseSelections(withSelection(databaseSelections.peek(), profileId, selection));
}

/** Every database of a connection that is already fetched (never triggers a fetch). */
export function knownDatabaseInfos(profileId: string): DatabaseInfo[] {
  const databases = stateOf<DatabasesResult>(databasesDataKey(profileId));
  return databases?.status === "loaded" ? databases.value.databases : [];
}

/** The databases a ClickHouse search / index refresh covers: the selected ones; `undefined` until the list is loaded. */
export function currentIndexScope(profileId: string): IndexScope | undefined {
  return indexScopeOf(knownDatabaseInfos(profileId), databaseSelections.value[profileId]);
}

/** The Redis database indexes the key search can scan: the ones with keys plus the default one (never triggers a fetch). */
export function knownRedisDatabaseIndexes(profileId: string): number[] {
  const state = stateOf<RedisDatabasesResult>(redisDatabasesDataKey(profileId));
  const defaultIndex = defaultRedisDatabaseIndex(findProfile(profileId)?.database);
  return redisDatabaseEntries(state?.status === "loaded" ? state.value.databases : [], defaultIndex).map((entry) => entry.index);
}

export const databasePicker = signal<{ profileId: string; anchorTop: number } | null>(null);

/** Opens the picker under the connection's row (its on-screen position is read from the tree). */
export function openDatabasePicker(profileId: string): void {
  void ensureDatabases(profileId);
  const rowElement = document.querySelector(`[data-testid="tree-row"][data-profile-id="${CSS.escape(profileId)}"]`);
  const anchorTop = rowElement ? rowElement.getBoundingClientRect().bottom : 80;
  databasePicker.value = { profileId, anchorTop };
}

export function setExpanded(key: string, expanded: boolean): void {
  const isExpanded = expandedKeys.peek().has(key);
  if (isExpanded === expanded) return;
  const next = new Set(expandedKeys.peek());
  if (expanded) next.add(key);
  else next.delete(key);
  expandedKeys.value = next;
}

const firstOpenedProfiles = new Set<string>();

/** Starts the fetches an expanded node needs (cache hits cost nothing; nothing here refreshes). */
function loadChildrenOf(row: ExplorerRow): Promise<void> {
  switch (row.type) {
    case "connection": return openConnection(row.profileId);
    case "database": {
      const kind = findProfile(row.profileId)?.kind;
      if (kind === "redis") return ensureRedisKeys(row.profileId, row.database);
      return kind === "clickhouse" ? ensureObjects(row.profileId, row.database, "") : ensureSchemas(row.profileId, row.database);
    }
    case "schema": return ensureObjects(row.profileId, row.database, row.schema);
    case "file": return row.entry.folder ? ensureFiles(row.profileId, row.entry.path) : ensureFileDescription(row.profileId, row.entry.path);
    case "consoles": return loadConsoleList(row.profileId); // local files: re-read on every expand
    case "object":
      return isDescribable(row.object.kind)
        ? ensureDescription(row.profileId, row.database, row.schema, row.object) : Promise.resolve();
    default: return Promise.resolve();
  }
}

/** Matches every tree key that belongs to the profile (the id is one of the key's separated fields). */
function profileKeyPattern(profileId: string): RegExp {
  return new RegExp(`\u001f${profileId.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(\u001f|$)`);
}

function hasRestoredChildren(profileId: string): boolean {
  const ownConnectionKey = connectionKey(profileId);
  const belongsToProfile = profileKeyPattern(profileId);
  for (const key of expandedKeys.peek()) if (key !== ownConnectionKey && belongsToProfile.test(key)) return true;
  return false;
}

/** Expands a connection; the first time in this session its default database is expanded too. */
async function openConnection(profileId: string): Promise<void> {
  // Redis: only the database list; no keyspace is scanned until a database row is expanded
  if (findProfile(profileId)?.kind === "redis") return ensureRedisDatabases(profileId);
  if (findProfile(profileId)?.kind === "s3") return ensureFiles(profileId, "");
  await ensureDatabases(profileId);
  if (firstOpenedProfiles.has(profileId)) return;
  if (hasRestoredChildren(profileId)) { firstOpenedProfiles.add(profileId); return; } // keep the saved layout
  const databases = stateOf<DatabasesResult>(databasesDataKey(profileId));
  if (databases?.status !== "loaded") return;
  firstOpenedProfiles.add(profileId);
  const shownDatabases = visibleDatabases(databases.value.databases, databaseSelections.peek()[profileId]);
  const defaultDatabase = shownDatabases.find((database) => database.isDefault) ?? shownDatabases[0];
  if (!defaultDatabase) return;
  setExpanded(databaseKey(profileId, defaultDatabase.name), true);
  if (findProfile(profileId)?.kind === "clickhouse") await ensureObjects(profileId, defaultDatabase.name, "");
  else await ensureSchemas(profileId, defaultDatabase.name);
}

export function expandRow(row: ExplorerRow): void {
  if (!("expanded" in row)) return;
  setExpanded(row.key, true);
  void loadChildrenOf(row);
}

export function collapseRow(row: ExplorerRow): void {
  if ("expanded" in row) setExpanded(row.key, false);
}

export function toggleRow(row: ExplorerRow): void {
  if (!("expanded" in row)) return;
  if (row.expanded) collapseRow(row);
  else expandRow(row);
}

/** Selecting a Postgres node also scopes the explorer search to that node's database. */
export function selectRow(row: ExplorerRow): void {
  selectedKey.value = row.key;
  if (!("profileId" in row)) return;
  selectProfile(row.profileId);
  if (findProfile(row.profileId)?.kind === "postgres" && "database" in row && row.database) {
    setSearchDatabase(row.profileId, row.database);
  }
}

/** Rows of the Consoles panel at the bottom of the sidebar (connections that have saved consoles). */
export const consoleRows = computed<ExplorerRow[]>(() => flattenConsoles({
  profiles: profiles.value.map((profile) => ({ id: profile.id, kind: profile.kind, name: profile.name, prod: profile.prod, host: profile.host, environment: profile.environment })),
  expanded: expandedKeys.value,
  data: dataReader,
}));

export const consolesPanelOpen = computed(() => expandedKeys.value.has(consolesRootKey));

export function toggleConsolesPanel(): void {
  setExpanded(consolesRootKey, !consolesPanelOpen.peek());
}

// While the panel is open, every connection's console list is read once (local files); `invalidateConsoleList`
// keeps them current after that, so a connection appears as soon as it gets its first console.
effect(() => {
  if (!consolesPanelOpen.value) return;
  for (const profile of profiles.value) {
    if (!consoleLists.peek().has(profile.id)) void loadConsoleList(profile.id);
  }
});

export const explorerRows = computed<ExplorerRow[]>(() => flattenExplorer({
  profiles: profiles.value.map((profile) => ({ id: profile.id, kind: profile.kind, name: profile.name, database: profile.database, prod: profile.prod, host: profile.host, environment: profile.environment })),
  expanded: expandedKeys.value,
  data: dataReader,
  databaseSelection: (profileId) => databaseSelections.value[profileId],
}));

// Restored expanded nodes load their children once, as each one appears in the tree (a connection's databases
// arrive, then its expanded database shows up and loads, and so on).
effect(() => {
  if (restoredKeysToLoad.size === 0) return;
  for (const row of explorerRows.value) {
    if (!("expanded" in row) || !row.expanded || !restoredKeysToLoad.has(row.key)) continue;
    restoredKeysToLoad.delete(row.key);
    void loadChildrenOf(row);
  }
});

// ---------- reveal (search result -> tree) ----------

export const scrollRequest = signal<{ key: string; nonce: number } | null>(null);
let scrollNonce = 0;

function requestScrollTo(key: string): void {
  selectedKey.value = key;
  scrollNonce += 1;
  scrollRequest.value = { key, nonce: scrollNonce };
}

/** Expands the path to `hit` in the tree, selects it and asks the tree to scroll to it. Never clears the search. */
export async function revealHit(profileId: string, hit: SearchHit): Promise<void> {
  const profile = findProfile(profileId);
  if (!profile) return;
  selectProfile(profileId);
  firstOpenedProfiles.add(profileId);
  setExpanded(connectionKey(profileId), true);
  await ensureDatabases(profileId);

  if (profile.kind === "clickhouse" && hit.database === "") {
    const functionsKey = groupKey(connectionKey(profileId), GLOBAL_FUNCTIONS_GROUP_ID);
    // The global functions come with a shown database's objects: use a selected one, never load an unselected database.
    const shownDatabaseName = newTabDatabase(knownDatabaseInfos(profileId), databaseSelections.peek()[profileId]);
    if (shownDatabaseName !== undefined) await ensureObjects(profileId, shownDatabaseName, "");
    setExpanded(functionsKey, true);
    requestScrollTo(objectKey(profileId, "", "", hit));
    return;
  }

  const database = hit.database || profile.database;
  setExpanded(databaseKey(profileId, database), true);
  const groupId = groupIdForKind(profile.kind, hit.kind);
  if (groupId === undefined) return;

  let scopeKey: string;
  let schema: string;
  if (profile.kind === "postgres") {
    await ensureSchemas(profileId, database);
    schema = hit.schema;
    scopeKey = schemaKey(profileId, database, schema);
    setExpanded(scopeKey, true);
    await ensureObjects(profileId, database, schema);
  } else {
    schema = database;
    scopeKey = databaseKey(profileId, database);
    await ensureObjects(profileId, database, "");
  }
  setExpanded(groupKey(scopeKey, groupId), true);

  // partitions are nested under their parent table: expand the chain of parents
  const objectsState = stateOf<ObjectsResult>(
    objectsDataKey(profileId, database, profile.kind === "postgres" ? schema : ""),
  );
  if (objectsState?.status === "loaded") {
    const node = primaryNode(objectsState.value, schema);
    let currentName = hit.parent;
    while (node && currentName !== undefined) {
      const parentObject = node.objects.find((candidate) => candidate.name === currentName && candidate.kind !== "view");
      if (!parentObject) break;
      setExpanded(objectKey(profileId, database, schema, parentObject), true);
      currentName = parentObject.parent;
    }
    const target = node?.objects.find((candidate) => (
      candidate.name === hit.name && candidate.kind === hit.kind && (candidate.arguments ?? "") === (hit.arguments ?? "")
    ));
    if (target) {
      requestScrollTo(objectKey(profileId, database, schema, target));
      return;
    }
  }
  requestScrollTo(objectKey(profileId, database, schema, hit));
}

// ---------- refresh (explicit user actions only) ----------

async function reportRefreshFailure(requestError: unknown): Promise<void> {
  await alertDialog({
    title: "Refresh failed",
    message: requestError instanceof Error ? requestError.message : String(requestError),
  });
}

/** Re-reads one database's (Postgres: or one schema's) listing from the server, then re-fetches what is shown of it. */
export async function refreshNode(row: ExplorerRow): Promise<void> {
  if (row.type !== "database" && row.type !== "schema") return;
  const profileId = row.profileId;
  const profile = findProfile(profileId);
  if (profile?.kind === "redis") {
    // reload the database's keys from cursor 0 and re-read the key counts (an explicit action; nothing runs on a timer)
    await Promise.all([ensureRedisKeys(profileId, row.database, true), ensureRedisDatabases(profileId, true)]);
    return;
  }
  try {
    if (row.type === "schema") {
      await refreshListing(profileId, row.database, row.schema);
      forgetForeignKeys(profileId, row.database);
      if (entries.peek().has(objectsDataKey(profileId, row.database, row.schema))) {
        await ensureObjects(profileId, row.database, row.schema, true);
      }
      return;
    }
    await refreshListing(profileId, row.database);
    forgetForeignKeys(profileId, row.database);
    if (profile?.kind === "clickhouse") {
      if (entries.peek().has(objectsDataKey(profileId, row.database, ""))) await ensureObjects(profileId, row.database, "", true);
      return;
    }
    const refetches: Promise<void>[] = [];
    for (const [key, entry] of entries.peek()) {
      if (entry.profileId !== profileId) continue;
      const isThisDatabase = key === schemasDataKey(profileId, row.database)
        || key.startsWith(dataKey("O", profileId, row.database, ""));
      if (!isThisDatabase) continue;
      if (expandedKeys.peek().has(entry.nodeKey) || key === schemasDataKey(profileId, row.database)) refetches.push(entry.refetch());
      else dropEntry(key);
    }
    await Promise.all(refetches);
  } catch (requestError) {
    await reportRefreshFailure(requestError);
  }
}

/**
 * `POST /index/refresh` for the selected databases only (the server drops their cached listings and rebuilds their
 * index slices), then re-fetches every expanded node.
 */
export async function refreshConnection(profileId: string): Promise<void> {
  if (findProfile(profileId)?.kind === "redis") {
    // re-read the database list and the keys of every expanded database
    const refetches: Promise<void>[] = [ensureRedisDatabases(profileId, true)];
    for (const [key, entry] of entries.peek()) {
      if (entry.profileId === profileId && key.startsWith(dataKey("RK", profileId, "")) && expandedKeys.peek().has(entry.nodeKey)) {
        refetches.push(entry.refetch());
      }
    }
    await Promise.all(refetches);
    return;
  }
  if (findProfile(profileId)?.kind === "s3") {
    // forget the server's listings and file indexes, then re-read every open folder
    try {
      await refreshFiles(profileId);
    } catch (requestError) {
      await reportRefreshFailure(requestError);
      return;
    }
    const refetches: Promise<void>[] = [];
    for (const [key, entry] of entries.peek()) {
      if (entry.profileId !== profileId) continue;
      if (entry.nodeKey === connectionKey(profileId) || expandedKeys.peek().has(entry.nodeKey)) refetches.push(entry.refetch());
      else dropEntry(key);
    }
    await Promise.all(refetches);
    return;
  }
  try {
    const needsScope = findProfile(profileId)?.kind === "clickhouse";
    if (needsScope && currentIndexScope(profileId) === undefined) await ensureDatabases(profileId);
    await refreshIndex(profileId, needsScope ? currentIndexScope(profileId) : undefined);
    forgetForeignKeys(profileId);
  } catch (requestError) {
    await reportRefreshFailure(requestError);
    return;
  }
  const refetches: Promise<void>[] = [];
  for (const [key, entry] of entries.peek()) {
    if (entry.profileId !== profileId) continue;
    // The database list is always re-read (cheap): the selection, the search scope and the tab selectors resolve against it.
    if (key === databasesDataKey(profileId) || expandedKeys.peek().has(entry.nodeKey)) refetches.push(entry.refetch());
    else dropEntry(key);
  }
  await Promise.all(refetches);
  rerunSearch();
}

/** Drops everything the explorer knows about a profile (deleted or pointed at another server). */
export function forgetExplorerProfile(profileId: string): void {
  const nextEntries = new Map(entries.peek());
  for (const [key, entry] of entries.peek()) if (entry.profileId === profileId) nextEntries.delete(key);
  entries.value = nextEntries;
  const nextExpanded = new Set<string>();
  const belongsToProfile = profileKeyPattern(profileId);
  for (const key of expandedKeys.peek()) if (!belongsToProfile.test(key)) nextExpanded.add(key);
  expandedKeys.value = nextExpanded;
  firstOpenedProfiles.delete(profileId);
  commitDatabaseSelections(withoutDatabaseSelection(databaseSelections.peek(), profileId));
  if (databasePicker.peek()?.profileId === profileId) databasePicker.value = null;
  forgetSearch(profileId);
  forgetRedisSearch(profileId);
  forgetConsoleList(profileId);
}

// ---------- object actions ----------

/** An object as the context menu sees it, whether it came from the tree or from a search hit. */
export interface ExplorerObjectTarget {
  profileId: string;
  database: string;
  schema: string;
  kind: ObjectKind;
  name: string;
  arguments?: string;
}

export function targetFromHit(profileId: string, hit: SearchHit): ExplorerObjectTarget {
  const profile = findProfile(profileId);
  return {
    profileId,
    database: hit.database || (profile?.kind === "postgres" ? profile.database : ""),
    schema: hit.schema,
    kind: hit.kind,
    name: hit.name,
    arguments: hit.arguments,
  };
}

export function targetFromRow(row: Extract<ExplorerRow, { type: "object" }>): ExplorerObjectTarget {
  return {
    profileId: row.profileId, database: row.database, schema: row.schema,
    kind: row.object.kind, name: row.object.name, arguments: row.object.arguments,
  };
}

function schemaPart(target: ExplorerObjectTarget): string {
  return target.schema || target.database;
}

export function quotedNameOf(target: ExplorerObjectTarget): string {
  return qualifiedName(profileDialect(findProfile(target.profileId)), schemaPart(target), target.name);
}

export function canOpenAsTable(target: ExplorerObjectTarget): boolean {
  return isSelectable(target.kind);
}

/** Opens the object as a table tab (focusing the one already open) and loads its rows. */
export function openObjectInNewTab(target: ExplorerObjectTarget): void {
  const profile = findProfile(target.profileId);
  if (!profile || !canOpenAsTable(target)) return;
  const { tab, created } = openTableTab(profile, target.database || profile.database, {
    objectKind: target.kind, schema: schemaPart(target), name: target.name,
  });
  if (created) void runTableTab(tab);
}

// ---------- S3 file actions ----------

/** A path as a table name in SQL: `"backups/2026/part-0.parquet"`. */
export function filePathInSql(path: string): string {
  return quoteIdentifier(path, "postgres");
}

/** The last part of a path; a folder's path ends with "/". */
function fileTitle(path: string): string {
  const trimmed = path.replace(/\/$/, "");
  return trimmed.slice(trimmed.lastIndexOf("/") + 1);
}

/** Opens a table file, or every table file under a folder (one format), as one table tab. */
export function openFileTable(profileId: string, path: string): void {
  const profile = findProfile(profileId);
  if (!profile) return;
  const title = fileTitle(path) || profile.name;
  const { tab, created } = openTableTab(profile, profile.database, { objectKind: "table", schema: "", name: path }, { title });
  if (created) void runTableTab(tab);
}

/** Opens a console with a starting query on the file or folder. */
export function queryFile(profileId: string, path: string): void {
  const profile = findProfile(profileId);
  if (!profile) return;
  openTab(profile, { sql: `SELECT *\nFROM ${filePathInSql(path)}\nLIMIT 100;\n`, title: fileTitle(path) || profile.name });
}

/** The s3:// address of a file or folder. */
export function fileUrl(profileId: string, path: string): string {
  const root = findProfile(profileId)?.database ?? "";
  return `s3://${root}/${path}`;
}

export function insertTextAtCursor(text: string): void {
  const tabId = activeTabId.peek();
  const editorView = tabId ? editorViewFor(tabId) : undefined;
  if (!editorView) return;
  editorView.dispatch(editorView.state.replaceSelection(text));
  editorView.focus();
}

// ---------- Redis key actions ----------

/** Opens a key as a tab (focusing the one already open) and loads it. */
export function openRedisKey(profileId: string, database: string, key: string): void {
  const profile = findProfile(profileId);
  if (!profile) return;
  const { tab, created } = openRedisKeyTab(profile, database, key);
  if (created) void loadRedisKeyTab(tab);
}

/**
 * Deletes a key (UNLINK through `edit/apply`) after a confirmation; a prod connection needs the key name typed.
 * The key leaves the loaded tree on success without any other request.
 */
export async function deleteRedisKey(target: { profileId: string; database: string; key: string; type: RedisType }): Promise<void> {
  const profile = findProfile(target.profileId);
  if (!profile) return;
  const message = `Delete ${target.key} from db${target.database} on ${profile.name}? This cannot be undone.`;
  const confirmed = profile.prod
    ? await typedConfirmDialog({ title: "Delete key on PRODUCTION", message, confirmLabel: "Delete", typedText: target.key })
    : await confirmDialog({ title: "Delete key", message, confirmLabel: "Delete", destructive: true });
  if (!confirmed) return;
  try {
    await applyRedisEdit(target.profileId, {
      db: target.database, key: target.key, keyType: target.type, edits: [{ op: "unlink" }],
      ...(profile.prod ? { confirmKey: target.key } : {}),
    });
    forgetRedisKey(target.profileId, target.database, target.key);
  } catch (requestError) {
    const typeChanged = requestError instanceof ApiError && requestError.status === 409;
    await alertDialog({
      title: "Could not delete the key",
      message: typeChanged
        ? `${target.key} changed type since the tree was loaded. Refresh the database and try again.`
        : requestError instanceof Error ? requestError.message : String(requestError),
    });
  }
}

export function openQueryTabHere(profileId: string, database: string): void {
  const profile = findProfile(profileId);
  if (profile) void startNewConsole(profile, database);
}

/** Opens a saved console; a database that is no longer selected for the connection falls back to the connection's default. */
export async function openConsoleFromList(profileId: string, consoleInfo: ConsoleInfo): Promise<void> {
  const profile = findProfile(profileId);
  if (!profile) return;
  const selection = databaseSelections.peek()[profileId];
  const known = knownDatabaseInfos(profileId);
  const stillSelected = profile.kind === "redis" || profile.kind === "s3" || consoleInfo.database === "" || known.length === 0
    || selectedDatabaseNames(known, selection).has(consoleInfo.database);
  await openSavedConsole(profile, consoleInfo, stillSelected ? undefined : profile.database);
}

/**
 * Opens a query tab for a connection (connection row, "New query tab"): on its default database if that is selected,
 * else on the first selected one, so a tab never starts on a database the user deselected.
 */
export async function openConnectionTab(profile: Profile): Promise<void> {
  const selection = databaseSelections.peek()[profile.id];
  const defaultIsSelected = profile.kind === "redis" || profile.kind === "s3" || selection === undefined || selection.all
    || selection.names.includes(profile.database);
  if (defaultIsSelected) {
    await startNewConsole(profile);
    return;
  }
  await ensureDatabases(profile.id);
  const database = newTabDatabase(knownDatabaseInfos(profile.id), selection);
  await startNewConsole(profile, database);
}

/** Opens the object's DDL in a new tab as plain text (it is not run). */
export async function showDefinition(target: ExplorerObjectTarget): Promise<void> {
  const profile = findProfile(target.profileId);
  if (!profile) return;
  try {
    const definition = await fetchDefinition(target.profileId, {
      database: target.database, schema: target.schema, kind: target.kind, name: target.name, arguments: target.arguments,
    });
    const header = definition.approximate
      ? "-- approximate: reconstructed from the catalog (comments, ownership, grants and storage options are not included)\n"
      : "";
    openTab(profile, {
      database: target.database || profile.database,
      sql: `${header}${definition.sql}`,
      title: `${target.name} DDL`,
    });
  } catch (requestError) {
    await alertDialog({
      title: "Could not load definition",
      message: requestError instanceof Error ? requestError.message : String(requestError),
    });
  }
}

/** Copies the connection's URL; the password is read from the Keychain only when it is asked for. */
export async function copyConnectionUrl(profile: Profile, withPassword: boolean): Promise<boolean> {
  try {
    const url = buildConnectionUrl(profile, withPassword ? await fetchProfilePassword(profile.id) : "");
    await setClipboard(url).catch(() => copyText(url));
    return true;
  } catch (requestError) {
    await alertDialog({ title: "Could not copy the URL", message: requestError instanceof Error ? requestError.message : String(requestError) });
    return false;
  }
}

export async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    return;
  } catch {
    /* fall back to a hidden textarea (older WebKit) */
  }
  const textArea = document.createElement("textarea");
  textArea.value = text;
  textArea.style.position = "fixed";
  textArea.style.opacity = "0";
  document.body.appendChild(textArea);
  textArea.select();
  document.execCommand("copy");
  textArea.remove();
}

/** Inserts the quoted, qualified name at the cursor of the active editor. */
export function insertNameAtCursor(target: ExplorerObjectTarget): void {
  const tabId = activeTabId.peek();
  const editorView = tabId ? editorViewFor(tabId) : undefined;
  if (!editorView) return;
  editorView.dispatch(editorView.state.replaceSelection(quotedNameOf(target)));
  editorView.focus();
}

/** Fetches the connection's database list (cache read on the server; used by the selectors). */
export function loadDatabases(profileId: string): Promise<void> {
  return ensureDatabases(profileId);
}

/** The number of databases of a Redis server (`CONFIG GET databases`, 16 when the server hides it); loads the list once. */
export function redisDatabaseCount(profileId: string): number {
  const state = stateOf<RedisDatabasesResult>(redisDatabasesDataKey(profileId));
  return state?.status === "loaded" ? state.value.count : 16;
}
