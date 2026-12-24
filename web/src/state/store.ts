import { signal, type Signal } from "@preact/signals";
import type { CellValue, Column, EditTarget, Profile, QueryErrorEvent, QuerySummary, RedisKeySpec } from "../types";
import { emptyPendingEdits, type PendingEdits } from "./edits";
import type { RunReport } from "./runReport";
import type { SqlDialect } from "../components/columnFilters";
import type { SortKey } from "../components/sqlWrap";
import {
  migratePersistedTabs, migratedTableSpec, nextConsoleTitle, type PersistedTab, type PersistedTableSpec, type TabKind, type TableSpec,
} from "./tabModel";

// ---------- profiles ----------

export const profiles = signal<Profile[]>([]);
export const profilesLoaded = signal(false);

function dialectOfKind(profileKind: Profile["kind"]): SqlDialect {
  return profileKind === "clickhouse" ? "clickhouse" : "postgres";
}

export function findProfile(profileId: string): Profile | undefined {
  return profiles.value.find((profile) => profile.id === profileId);
}

export function profileColor(profile: Profile | undefined): string | undefined {
  if (!profile) return undefined;
  return profile.color ?? (profile.prod ? "#ef4444" : undefined);
}

// ---------- editor tabs ----------

export interface EditorTab {
  id: string; // also the server-side sessionId
  profileId: string;
  database: string;
  /** Consoles: `console N` (or `<table> DDL`). Table tabs: the table name; the tab bar disambiguates duplicates. */
  title: string;
  kind: TabKind;
  /** Table tabs only. Mutated in place by `updateTableSpec` (the tab object is shared with running queries). */
  table?: TableSpec;
  /** Redis key tabs only: the key (the database index is `database`). */
  redisKey?: RedisKeySpec;
  /** Saved consoles: the console file this tab edits (autosaved by `state/consoles.ts`). Absent for `<table> DDL` tabs. */
  consoleId?: string;
  /** Pinned tabs sit first, skip "Close others"/"Close all" and have no close button. */
  pinned?: boolean;
  sql: string; // kept in sync with the editor without notifying (see updateTabSql); unused by table tabs
}

const TABS_STORAGE_KEY = "dbpad.tabs";
const SQL_STORAGE_PREFIX = "dbpad.sql.";

interface PersistedTabs {
  tabs: PersistedTab[];
  activeTabId: string | null;
}

function loadPersistedTabs(): { tabs: EditorTab[]; activeTabId: string | null } {
  try {
    const rawText = localStorage.getItem(TABS_STORAGE_KEY);
    if (!rawText) return { tabs: [], activeTabId: null };
    const persisted = JSON.parse(rawText) as PersistedTabs;
    const restoredTabs = migratePersistedTabs(persisted.tabs, (profileId) => {
      const profile = profiles.peek().find((candidate) => candidate.id === profileId);
      return profile ? dialectOfKind(profile.kind) : undefined;
    }).map((persistedTab): EditorTab => ({
      id: persistedTab.id,
      profileId: persistedTab.profileId,
      database: persistedTab.database,
      title: persistedTab.title,
      kind: persistedTab.kind ?? "console",
      table: persistedTab.table,
      redisKey: persistedTab.redisKey,
      consoleId: persistedTab.consoleId,
      ...(persistedTab.pinned ? { pinned: true } : {}),
      // saved consoles load their text from the server (state/consoles.ts)
      sql: persistedTab.consoleId ? "" : localStorage.getItem(SQL_STORAGE_PREFIX + persistedTab.id) ?? "",
    }));
    return { tabs: restoredTabs, activeTabId: persisted.activeTabId };
  } catch {
    return { tabs: [], activeTabId: null };
  }
}

/**
 * Table tabs saved with per-column filter chips get them as WHERE text once their connection is known (the dialect
 * decides the literal syntax); restoring happens before the connections are loaded. Called after each profile load.
 */
export function finishColumnFilterMigration(): void {
  let migratedAny = false;
  for (const editorTab of editorTabs.peek()) {
    const persistedSpec: PersistedTableSpec | undefined = editorTab.table;
    if (!persistedSpec || persistedSpec.columnFilters === undefined) continue;
    const profile = profiles.peek().find((candidate) => candidate.id === editorTab.profileId);
    // a tab whose connection is gone is dropped by the caller; postgres is only a placeholder for it
    editorTab.table = migratedTableSpec(persistedSpec, profile ? dialectOfKind(profile.kind) : "postgres");
    migratedAny = true;
  }
  if (!migratedAny) return;
  editorTabs.value = [...editorTabs.peek()];
  persistTabs();
}

const restoredState = loadPersistedTabs();
export const editorTabs = signal<EditorTab[]>(restoredState.tabs);
export const activeTabId = signal<string | null>(restoredState.activeTabId ?? restoredState.tabs[0]?.id ?? null);

export function persistTabs(): void {
  const persisted: PersistedTabs = {
    tabs: editorTabs.value.map(({ id, profileId, database, title, kind, table, redisKey, consoleId, pinned }) => ({
      id, profileId, database, title, kind, table, redisKey, consoleId, ...(pinned ? { pinned: true } : {}),
    })),
    activeTabId: activeTabId.value,
  };
  localStorage.setItem(TABS_STORAGE_KEY, JSON.stringify(persisted));
}

export function activeTab(): EditorTab | undefined {
  return editorTabs.value.find((editorTab) => editorTab.id === activeTabId.value);
}

export interface OpenTabOptions {
  /** Defaults to the profile's database. */
  database?: string;
  /** Initial editor text. */
  sql?: string;
  /** Defaults to `console N` (numbered per connection). */
  title?: string;
}

/**
 * Opens a saved console (a `.sql` file): the tab is titled with the console's name. If the console is already open
 * its tab is focused instead.
 */
export function openConsoleTab(profile: Profile, consoleDocument: { id: string; name: string; database: string; text: string }): EditorTab {
  const openTabForConsole = editorTabs.peek().find((existingTab) => existingTab.consoleId === consoleDocument.id);
  if (openTabForConsole) {
    selectTab(openTabForConsole.id);
    return openTabForConsole;
  }
  const newTab: EditorTab = {
    id: crypto.randomUUID(),
    profileId: profile.id,
    database: consoleDocument.database || profile.database,
    title: consoleDocument.name,
    kind: "console",
    consoleId: consoleDocument.id,
    sql: consoleDocument.text,
  };
  editorTabs.value = [...editorTabs.value, newTab];
  activeTabId.value = newTab.id;
  persistTabs();
  return newTab;
}

/** Renames the tab's title in place (consoles: after the server accepted the new name). */
export function setTabTitle(tabId: string, title: string): void {
  const targetTab = editorTabs.peek().find((editorTab) => editorTab.id === tabId);
  if (!targetTab || targetTab.title === title) return;
  targetTab.title = title;
  editorTabs.value = [...editorTabs.peek()];
  persistTabs();
}

/** Opens an unsaved console tab (`<table> DDL`: it is never written to disk and is discarded when closed). */
export function openTab(profile: Profile, options: OpenTabOptions = {}): EditorTab {
  const connectionTitles = editorTabs.peek()
    .filter((existingTab) => existingTab.profileId === profile.id && existingTab.kind === "console")
    .map((existingTab) => existingTab.title);
  const newTab: EditorTab = {
    id: crypto.randomUUID(),
    profileId: profile.id,
    database: options.database ?? profile.database,
    title: options.title ?? nextConsoleTitle(connectionTitles),
    kind: "console",
    sql: options.sql ?? "",
  };
  if (newTab.sql) localStorage.setItem(SQL_STORAGE_PREFIX + newTab.id, newTab.sql);
  editorTabs.value = [...editorTabs.value, newTab];
  activeTabId.value = newTab.id;
  persistTabs();
  return newTab;
}

export interface OpenTableTabOptions {
  where?: string;
  orderBy?: string;
  /** The tab's title when the table's name is too long for one (an S3 path). */
  title?: string;
}

function sameTable(existingTab: EditorTab, profileId: string, database: string, table: Pick<TableSpec, "schema" | "name">): boolean {
  return existingTab.kind === "table" && existingTab.profileId === profileId && existingTab.database === database
    && existingTab.table?.schema === table.schema && existingTab.table.name === table.name;
}

/**
 * Opens a table tab, or focuses the one already showing the table. Opening with a WHERE text (foreign-key
 * navigation) always creates a new tab. `created` tells the caller whether it should run the query.
 */
export function openTableTab(
  profile: Profile, database: string, table: Pick<TableSpec, "objectKind" | "schema" | "name">,
  options: OpenTableTabOptions = {},
): { tab: EditorTab; created: boolean } {
  const hasFilters = (options.where ?? "") !== "";
  const existingTab = hasFilters ? undefined
    : editorTabs.peek().find((candidate) => sameTable(candidate, profile.id, database, table));
  if (existingTab) {
    selectTab(existingTab.id);
    return { tab: existingTab, created: false };
  }
  const newTab: EditorTab = {
    id: crypto.randomUUID(),
    profileId: profile.id,
    database,
    title: options.title ?? table.name,
    kind: "table",
    table: {
      objectKind: table.objectKind, schema: table.schema, name: table.name,
      where: options.where ?? "", orderBy: options.orderBy ?? "",
    },
    sql: "",
  };
  editorTabs.value = [...editorTabs.value, newTab];
  activeTabId.value = newTab.id;
  persistTabs();
  return { tab: newTab, created: true };
}

/** Opens a Redis key tab, or focuses the one already showing the key. `created` tells the caller whether it should load it. */
export function openRedisKeyTab(profile: Profile, databaseIndex: string, key: string): { tab: EditorTab; created: boolean } {
  const existingTab = editorTabs.peek().find((candidate) => (
    candidate.kind === "redisKey" && candidate.profileId === profile.id && candidate.database === databaseIndex
    && candidate.redisKey?.key === key
  ));
  if (existingTab) {
    selectTab(existingTab.id);
    return { tab: existingTab, created: false };
  }
  const newTab: EditorTab = {
    id: crypto.randomUUID(), profileId: profile.id, database: databaseIndex, title: key, kind: "redisKey", redisKey: { key }, sql: "",
  };
  editorTabs.value = [...editorTabs.value, newTab];
  activeTabId.value = newTab.id;
  persistTabs();
  return { tab: newTab, created: true };
}

/** Changes a table tab's query state in place and saves it. */
export function updateTableSpec(tabId: string, changes: Partial<Pick<TableSpec, "where" | "orderBy">>): void {
  const targetTab = editorTabs.peek().find((editorTab) => editorTab.id === tabId);
  if (!targetTab?.table) return;
  Object.assign(targetTab.table, changes);
  editorTabs.value = [...editorTabs.peek()];
  persistTabs();
}

/**
 * Changes the tab's default database. The tab object is mutated in place (not replaced) because the editor's key
 * bindings hold the object from mount time and must see the new database on the next run.
 */
export function setTabDatabase(tabId: string, database: string): void {
  const targetTab = editorTabs.value.find((editorTab) => editorTab.id === tabId);
  if (!targetTab || targetTab.database === database) return;
  targetTab.database = database;
  editorTabs.value = [...editorTabs.value];
  persistTabs();
}

export function selectTab(tabId: string): void {
  activeTabId.value = tabId;
  persistTabs();
}

/** Pins or unpins a tab; pinned tabs are kept together at the front (each group keeps its order). */
export function setTabPinned(tabId: string, pinned: boolean): void {
  const targetTab = editorTabs.peek().find((editorTab) => editorTab.id === tabId);
  if (!targetTab || Boolean(targetTab.pinned) === pinned) return;
  targetTab.pinned = pinned;
  const pinnedTabs = editorTabs.peek().filter((editorTab) => editorTab.pinned);
  const unpinnedTabs = editorTabs.peek().filter((editorTab) => !editorTab.pinned);
  editorTabs.value = [...pinnedTabs, ...unpinnedTabs];
  persistTabs();
}

/** Called by `removeTab` (state/consoles.ts stops the tab's autosave); kept as a hook so the store does not import it. */
export const tabRemovedListeners: ((tabId: string) => void)[] = [];

/** Removes the tab locally (the caller is responsible for closing the server session). */
export function removeTab(tabId: string): void {
  for (const listener of tabRemovedListeners) listener(tabId);
  const remainingTabs = editorTabs.value.filter((editorTab) => editorTab.id !== tabId);
  if (activeTabId.value === tabId) {
    const closedIndex = editorTabs.value.findIndex((editorTab) => editorTab.id === tabId);
    activeTabId.value = remainingTabs[Math.min(closedIndex, remainingTabs.length - 1)]?.id ?? null;
  }
  editorTabs.value = remainingTabs;
  localStorage.removeItem(SQL_STORAGE_PREFIX + tabId);
  tabRuntimes.delete(tabId);
  persistTabs();
}

/** Persist SQL text without re-rendering anything (the editor owns the live text). */
export function updateTabSql(tabId: string, sql: string): void {
  const targetTab = editorTabs.value.find((editorTab) => editorTab.id === tabId);
  if (targetTab) targetTab.sql = sql;
  if (targetTab?.consoleId) return; // saved consoles are autosaved to their file instead
  localStorage.setItem(SQL_STORAGE_PREFIX + tabId, sql);
}

// ---------- results ----------

export type ResultState = "running" | "done" | "error" | "cancelled";

export interface ResultTab {
  id: string;
  /** The SQL that was actually executed (the wrapped statement when sort/filter is active). */
  sql: string;
  /** The statement as the user wrote it; sort/filter re-queries wrap this. */
  originalSql: string;
  /** Active sort keys (column positions) and WHERE text applied to `originalSql`. */
  sort: readonly SortKey[];
  filter: string;
  /** Per-column pixel widths; empty until the grid computes defaults. Lives here so pin/switch keeps it. */
  columnWidths: Signal<number[]>;
  rowCap: number;
  startedAt: number;
  pinned: Signal<boolean>;
  /** The name the user gave this result; "" = the start of its statement. Kept by re-runs and re-queries. */
  customTitle: Signal<string>;
  state: Signal<ResultState>;
  columns: Signal<Column[]>;
  /** Mutated while streaming; `rowCount` is the throttled reactive view of rows.length. */
  rows: CellValue[][];
  rowCount: Signal<number>;
  elapsedMs: Signal<number>;
  summary: Signal<QuerySummary | null>;
  error: Signal<QueryErrorEvent | null>;
  /** Postgres only: null until `/api/edit/describe` answered (or for ClickHouse, which never calls it). */
  editTarget: Signal<EditTarget | null>;
  pending: Signal<PendingEdits>;
  /** Red message in the pending-changes bar (failed preview/apply); pending edits are kept. */
  editError: Signal<string>;
  /** A preview/apply request is in flight. */
  editBusy: Signal<boolean>;
  /** Brief hint (e.g. "column not editable"). */
  editHint: Signal<string>;
  /**
   * The result this one replaced (sort, WHERE, filters, reload). Shown dimmed while this one runs and has no rows
   * yet, so the table doesn't vanish; cleared when this one finishes.
   */
  previous: ResultTab | null;
}

export interface ResultTabSeed {
  originalSql?: string;
  sort?: readonly SortKey[];
  filter?: string;
  columnWidths?: number[];
}

export function createResultTab(sql: string, rowCap: number, seed: ResultTabSeed = {}): ResultTab {
  return {
    id: crypto.randomUUID(),
    sql,
    originalSql: seed.originalSql ?? sql,
    sort: seed.sort ?? [],
    filter: seed.filter ?? "",
    columnWidths: signal<number[]>(seed.columnWidths ?? []),
    rowCap,
    startedAt: performance.now(),
    pinned: signal(false),
    customTitle: signal(""),
    state: signal<ResultState>("running"),
    columns: signal<Column[]>([]),
    rows: [],
    rowCount: signal(0),
    elapsedMs: signal(0),
    summary: signal<QuerySummary | null>(null),
    error: signal<QueryErrorEvent | null>(null),
    editTarget: signal<EditTarget | null>(null),
    pending: signal<PendingEdits>(emptyPendingEdits()),
    editError: signal(""),
    editBusy: signal(false),
    editHint: signal(""),
    previous: null,
  };
}

export interface TabRuntime {
  resultTabs: Signal<ResultTab[]>;
  activeResultId: Signal<string | null>;
  runningQueryId: Signal<string | null>;
  stopRequested: boolean;
  /** Edits were applied inside the tab's open transaction; cleared by COMMIT/ROLLBACK or dismissing. */
  transactionNotice: Signal<boolean>;
  /** The connection's settings were edited: the server restarted this tab's session. */
  settingsChangedNotice: Signal<boolean>;
  /** The session was inside an open transaction after the last statement that reached it. */
  inTransaction: Signal<boolean>;
  /** The running batch; `runningQueryId` then holds the batch id for its whole duration. */
  activeBatch: { profileId: string; cancel: () => void } | null;
  /** The report of the last batch (no result rows); replaced by the next one. */
  runReport: Signal<RunReport | null>;
  /** Its strip entry was closed with ×. */
  runReportHidden: Signal<boolean>;
  /** The batch ended while the user was looking at something else. */
  runReportAttention: Signal<boolean>;
  /** The user clicked in the result strip since the batch started, so it no longer moves the view. */
  userPickedView: boolean;
}

/** `activeResultId` value while the run report is shown. */
export const RUN_REPORT_VIEW = "run-report";

const tabRuntimes = new Map<string, TabRuntime>();

export function runtimeFor(tabId: string): TabRuntime {
  let runtime = tabRuntimes.get(tabId);
  if (!runtime) {
    runtime = {
      resultTabs: signal<ResultTab[]>([]),
      activeResultId: signal<string | null>(null),
      runningQueryId: signal<string | null>(null),
      stopRequested: false,
      transactionNotice: signal(false),
      settingsChangedNotice: signal(false),
      inTransaction: signal(false),
      activeBatch: null,
      runReport: signal<RunReport | null>(null),
      runReportHidden: signal(false),
      runReportAttention: signal(false),
      userPickedView: false,
    };
    tabRuntimes.set(tabId, runtime);
  }
  return runtime;
}

// ---------- toolbar / panels ----------

const ROW_CAP_STORAGE_KEY = "dbpad.rowCap";
export const ROW_CAP_OPTIONS = [100, 500, 1000, 5000, 10000, 100000];
export const rowCap = signal<number>(Number(localStorage.getItem(ROW_CAP_STORAGE_KEY)) || 1000);

export function setRowCap(newRowCap: number): void {
  rowCap.value = newRowCap;
  localStorage.setItem(ROW_CAP_STORAGE_KEY, String(newRowCap));
}

export const historyOpen = signal(false);
/** Bumped after every run so the history panel refetches. */
export const historyVersion = signal(0);
