import { describe, expect, it } from "vitest";
import type { DatabaseInfo } from "../../types";
import {
  draftFromSelection, filterDatabaseNames, indexScopeKey, indexScopeOf, indexScopeParams, loadDatabaseSelections,
  newTabDatabase, saveDatabaseSelections, setAllDatabases, toggleDatabase, toolbarDatabaseOptions,
  visibleDatabases, withoutDatabaseSelection, withSelection,
  type SelectionStorage,
} from "./databaseSelection";

const DATABASES: DatabaseInfo[] = [
  { name: "app", isDefault: true }, { name: "analytics", isDefault: false }, { name: "zeta", isDefault: false },
];
const namesOf = (databases: DatabaseInfo[]): string[] => databases.map((database) => database.name);

function memoryStorage(): SelectionStorage {
  const data: Record<string, string> = {};
  return { getItem: (key) => data[key] ?? null, setItem: (key, value) => { data[key] = value; } };
}

describe("database selection", () => {
  it("shows only the default database without a saved choice", () => {
    expect(namesOf(visibleDatabases(DATABASES, undefined))).toEqual(["app"]);
  });

  it("shows everything, including later ones, when All is on", () => {
    const withNew = [...DATABASES, { name: "created_later", isDefault: false }];
    expect(namesOf(visibleDatabases(withNew, { all: true, names: [] }))).toHaveLength(4);
  });

  it("keeps the incoming order and ignores selected databases that no longer exist", () => {
    const selection = { all: false, names: ["zeta", "gone", "app"] };
    expect(namesOf(visibleDatabases(DATABASES, selection))).toEqual(["app", "zeta"]);
  });

  it("filters the list alphabetically by case-insensitive substring", () => {
    expect(namesOf(filterDatabaseNames(DATABASES, ""))).toEqual(["analytics", "app", "zeta"]);
    expect(namesOf(filterDatabaseNames(DATABASES, " AP "))).toEqual(["app"]);
  });

  it("unchecking one database while All is on turns All off and keeps the rest", () => {
    const draft = toggleDatabase({ all: true, names: [] }, DATABASES, "zeta");
    expect(draft.all).toBe(false);
    expect([...draft.names].sort()).toEqual(["analytics", "app"]);
    expect(setAllDatabases(draft, true).all).toBe(true);
    expect(draftFromSelection(DATABASES, undefined)).toEqual({ all: false, names: ["app"] });
  });

  it("persists per connection and drops an entry on delete", () => {
    const storage = memoryStorage();
    let selections = withSelection({}, "pg-1", { all: false, names: ["app", "zeta"] });
    selections = withSelection(selections, "ch-1", { all: true, names: [] });
    saveDatabaseSelections(storage, selections);
    const afterRestart = loadDatabaseSelections(storage);
    expect(afterRestart).toEqual(selections);
    expect(withoutDatabaseSelection(afterRestart, "pg-1")).toEqual({ "ch-1": { all: true, names: [] } });
  });

  it("scopes search and refresh requests to exactly the selected databases", () => {
    // no saved choice = only the default database
    expect(indexScopeOf(DATABASES, undefined)).toEqual({ all: false, names: ["app"] });
    expect(indexScopeParams(indexScopeOf(DATABASES, undefined)!)).toEqual({ databases: "app" });
    // names come back in the database list's order, and vanished ones are dropped
    const picked = indexScopeOf(DATABASES, { all: false, names: ["zeta", "gone", "app"] })!;
    expect(indexScopeParams(picked)).toEqual({ databases: "app,zeta" });
    // "All databases" is allDatabases=1, not a list (it includes databases created later)
    const everything = indexScopeOf(DATABASES, { all: true, names: [] })!;
    expect(indexScopeParams(everything)).toEqual({ allDatabases: "1" });
  });

  it("never turns an unresolved or empty selection into 'everything'", () => {
    expect(indexScopeOf([], undefined)).toBeUndefined();
    expect(indexScopeOf(DATABASES, { all: false, names: ["gone"] })).toBeUndefined();
    expect(indexScopeKey(undefined)).toBe("");
    expect(indexScopeKey(indexScopeOf(DATABASES, { all: false, names: ["app", "zeta"] }))).not.toBe(
      indexScopeKey(indexScopeOf(DATABASES, { all: false, names: ["app"] })),
    );
  });

  it("lists only selected databases in the tab selector, plus a deselected current one marked muted", () => {
    const selection = { all: false, names: ["app", "zeta"] };
    expect(toolbarDatabaseOptions(DATABASES, selection, "app")).toEqual([
      { name: "app", muted: false }, { name: "zeta", muted: false },
    ]);
    expect(toolbarDatabaseOptions(DATABASES, selection, "analytics")).toEqual([
      { name: "app", muted: false }, { name: "zeta", muted: false }, { name: "analytics", muted: true },
    ]);
  });

  it("opens new tabs on the default database if selected, else the first selected one", () => {
    expect(newTabDatabase(DATABASES, undefined)).toBe("app");
    expect(newTabDatabase(DATABASES, { all: false, names: ["zeta", "analytics"] })).toBe("analytics");
    expect(newTabDatabase([], undefined)).toBeUndefined();
  });
});
