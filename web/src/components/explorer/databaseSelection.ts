import type { DatabaseInfo } from "../../types";

/**
 * Which databases a connection shows in the explorer tree (DataGrip's "choose databases").
 * `all` = show every database, including ones created later; otherwise only `names`.
 * A connection without a saved choice shows only its default database.
 */
export interface DatabaseSelection { all: boolean; names: string[] }
export type DatabaseSelections = Record<string, DatabaseSelection>;

export const DATABASE_SELECTION_STORAGE_KEY = "dbpad.explorerDatabases";
/** The filter input appears only when there are more databases than this. */
export const DATABASE_FILTER_THRESHOLD = 10;

export interface SelectionStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

export function defaultDatabaseOf(databases: readonly DatabaseInfo[]): DatabaseInfo | undefined {
  return databases.find((database) => database.isDefault) ?? databases[0];
}

/** The names a selection resolves to against the databases that exist now (missing ones are ignored). */
export function selectedDatabaseNames(
  databases: readonly DatabaseInfo[], selection: DatabaseSelection | undefined,
): Set<string> {
  if (selection?.all) return new Set(databases.map((database) => database.name));
  if (selection === undefined) {
    const defaultDatabase = defaultDatabaseOf(databases);
    return new Set(defaultDatabase ? [defaultDatabase.name] : []);
  }
  const existingNames = new Set(databases.map((database) => database.name));
  return new Set(selection.names.filter((name) => existingNames.has(name)));
}

/** The databases the tree shows, in their incoming order. */
export function visibleDatabases(
  databases: readonly DatabaseInfo[], selection: DatabaseSelection | undefined,
): DatabaseInfo[] {
  if (selection?.all) return [...databases];
  const names = selectedDatabaseNames(databases, selection);
  return databases.filter((database) => names.has(database.name));
}

/** Names for the popover list: alphabetical, optionally narrowed by a case-insensitive substring filter. */
export function filterDatabaseNames(databases: readonly DatabaseInfo[], filterText: string): DatabaseInfo[] {
  const needle = filterText.trim().toLowerCase();
  return [...databases]
    .sort((left, right) => left.name.localeCompare(right.name))
    .filter((database) => needle === "" || database.name.toLowerCase().includes(needle));
}

/** The draft a popover starts from: what is effectively shown right now. */
export function draftFromSelection(
  databases: readonly DatabaseInfo[], selection: DatabaseSelection | undefined,
): DatabaseSelection {
  return {
    all: selection?.all === true,
    names: [...selectedDatabaseNames(databases, selection)],
  };
}

/** Toggles one database in a draft; unchecking one while "All databases" is on turns "All" off and keeps the rest. */
export function toggleDatabase(
  draft: DatabaseSelection, databases: readonly DatabaseInfo[], name: string,
): DatabaseSelection {
  const current = draft.all ? databases.map((database) => database.name) : draft.names;
  const names = current.includes(name) ? current.filter((candidate) => candidate !== name) : [...current, name];
  return { all: false, names };
}

export function setAllDatabases(draft: DatabaseSelection, all: boolean): DatabaseSelection {
  return all ? { all: true, names: draft.names } : { all: false, names: draft.names };
}

/**
 * The databases a ClickHouse search or index refresh covers: exactly the selected ones. `all` stays "all" (including
 * databases created later, still fetched one by one by the server).
 */
export interface IndexScope { all: boolean; names: string[] }

/** The scope of a selection; `undefined` while the database list is not loaded yet or nothing is selected (never "everything"). */
export function indexScopeOf(
  databases: readonly DatabaseInfo[], selection: DatabaseSelection | undefined,
): IndexScope | undefined {
  if (selection?.all) return { all: true, names: [] };
  const names = visibleDatabases(databases, selection).map((database) => database.name);
  return names.length === 0 ? undefined : { all: false, names };
}

/** Query parameters of `/search` and `/index/refresh`: `allDatabases=1` or `databases=a,b,c`. */
export function indexScopeParams(scope: IndexScope): Record<string, string> {
  return scope.all ? { allDatabases: "1" } : { databases: scope.names.join(",") };
}

/** A stable text for a scope, to tell when it changed. */
export function indexScopeKey(scope: IndexScope | undefined): string {
  if (!scope) return "";
  return scope.all ? "*" : scope.names.join("\u001f");
}

export interface DatabaseOption { name: string; /** deselected, but still the tab's current database */ muted: boolean }

/**
 * The per-tab database selector's options: the selected databases, plus the tab's current database when it was
 * deselected since (so an open tab is not broken), marked muted.
 */
export function toolbarDatabaseOptions(
  databases: readonly DatabaseInfo[], selection: DatabaseSelection | undefined, currentDatabase: string,
): DatabaseOption[] {
  const options: DatabaseOption[] = visibleDatabases(databases, selection).map((database) => ({ name: database.name, muted: false }));
  if (currentDatabase && !options.some((option) => option.name === currentDatabase)) {
    options.push({ name: currentDatabase, muted: true });
  }
  return options;
}

/** The database a new tab on a connection opens on: the default if it is selected, else the first selected one. */
export function newTabDatabase(
  databases: readonly DatabaseInfo[], selection: DatabaseSelection | undefined,
): string | undefined {
  const shown = visibleDatabases(databases, selection);
  return (shown.find((database) => database.isDefault) ?? shown[0])?.name;
}

export function withSelection(
  selections: DatabaseSelections, profileId: string, selection: DatabaseSelection,
): DatabaseSelections {
  return { ...selections, [profileId]: { all: selection.all, names: [...selection.names] } };
}

export function withoutDatabaseSelection(selections: DatabaseSelections, profileId: string): DatabaseSelections {
  if (!(profileId in selections)) return selections;
  const next = { ...selections };
  delete next[profileId];
  return next;
}

export function loadDatabaseSelections(storage: SelectionStorage): DatabaseSelections {
  try {
    const rawText = storage.getItem(DATABASE_SELECTION_STORAGE_KEY);
    if (!rawText) return {};
    const parsed: unknown = JSON.parse(rawText);
    if (!parsed || typeof parsed !== "object") return {};
    const selections: DatabaseSelections = {};
    for (const [profileId, entry] of Object.entries(parsed as Record<string, unknown>)) {
      if (!entry || typeof entry !== "object") continue;
      const { all, names } = entry as { all?: unknown; names?: unknown };
      selections[profileId] = {
        all: all === true,
        names: Array.isArray(names) ? names.filter((name): name is string => typeof name === "string") : [],
      };
    }
    return selections;
  } catch {
    return {};
  }
}

export function saveDatabaseSelections(storage: SelectionStorage, selections: DatabaseSelections): void {
  try {
    storage.setItem(DATABASE_SELECTION_STORAGE_KEY, JSON.stringify(selections));
  } catch {
    /* storage unavailable: the choice is simply not remembered */
  }
}
