import { describe, expect, it } from "vitest";
import {
  loadPersistedSearches, loadRecentSearches, MAX_RECENT_SEARCHES, RECENT_SEARCHES_STORAGE_KEY, savePersistedSearches,
  saveRecentSearches, SEARCH_STORAGE_KEY, withoutRecentSearches, withoutSearch, withRecentSearch, withSearchPatch,
  type KeyValueStorage,
} from "./explorerSearch";

function memoryStorage(initial: Record<string, string> = {}): KeyValueStorage & { data: Record<string, string> } {
  const data = { ...initial };
  return { data, getItem: (key) => data[key] ?? null, setItem: (key, value) => { data[key] = value; } };
}

describe("search persistence", () => {
  it("round-trips per-connection queries and database scopes (survives a restart)", () => {
    const storage = memoryStorage();
    let searches = withSearchPatch({}, "pg-1", { query: "users", database: "analytics" });
    searches = withSearchPatch(searches, "ch-1", { query: "events" });
    savePersistedSearches(storage, searches);

    const afterRestart = loadPersistedSearches(storage);
    expect(afterRestart).toEqual({
      "pg-1": { query: "users", database: "analytics" },
      "ch-1": { query: "events" },
    });
  });

  it("keeps the database scope when the query is cleared, and drops entries that become empty", () => {
    let searches = withSearchPatch({}, "pg-1", { query: "users", database: "analytics" });
    searches = withSearchPatch(searches, "pg-1", { query: "" });
    expect(searches["pg-1"]).toEqual({ query: "", database: "analytics" });
    expect(withSearchPatch({ a: { query: "x" } }, "a", { query: "" })).toEqual({});
  });

  it("does not touch other connections when one changes or is forgotten", () => {
    const searches = { a: { query: "one" }, b: { query: "two" } };
    expect(withSearchPatch(searches, "a", { query: "uno" }).b).toEqual({ query: "two" });
    expect(withoutSearch(searches, "a")).toEqual({ b: { query: "two" } });
  });

  it("ignores corrupt storage", () => {
    expect(loadPersistedSearches(memoryStorage({ [SEARCH_STORAGE_KEY]: "{nope" }))).toEqual({});
    expect(loadPersistedSearches(memoryStorage({ [SEARCH_STORAGE_KEY]: '{"a":5,"b":{"query":7},"c":{"query":"ok"}}' })))
      .toEqual({ c: { query: "ok" } });
  });
});

describe("recent searches", () => {
  it("round-trips a connection's recent queries (survives a restart)", () => {
    const storage = memoryStorage();
    const recents = withRecentSearch({}, "ch-1", "campaign details");
    saveRecentSearches(storage, recents);
    expect(loadRecentSearches(storage)).toEqual({ "ch-1": ["campaign details"] });
  });

  it("moves a repeated query to the front instead of duplicating it, case-insensitively", () => {
    let recents = withRecentSearch({}, "ch-1", "orders");
    recents = withRecentSearch(recents, "ch-1", "events");
    recents = withRecentSearch(recents, "ch-1", "ORDERS");
    expect(recents["ch-1"]).toEqual(["ORDERS", "events"]);
  });

  it("caps the list per connection and drops blank queries", () => {
    let recents: ReturnType<typeof withRecentSearch> = {};
    for (let queryNumber = 0; queryNumber < MAX_RECENT_SEARCHES + 3; queryNumber++) {
      recents = withRecentSearch(recents, "ch-1", `q${queryNumber}`);
    }
    expect(recents["ch-1"]).toHaveLength(MAX_RECENT_SEARCHES);
    expect(recents["ch-1"][0]).toBe(`q${MAX_RECENT_SEARCHES + 2}`);
    expect(withRecentSearch({}, "ch-1", "   ")).toEqual({});
  });

  it("does not touch other connections when one is cleared", () => {
    const recents = withRecentSearch(withRecentSearch({}, "a", "one"), "b", "two");
    expect(withoutRecentSearches(recents, "a")).toEqual({ b: ["two"] });
  });

  it("ignores corrupt storage", () => {
    expect(loadRecentSearches(memoryStorage({ [RECENT_SEARCHES_STORAGE_KEY]: "{nope" }))).toEqual({});
    expect(loadRecentSearches(memoryStorage({ [RECENT_SEARCHES_STORAGE_KEY]: '{"a":5,"b":["ok",7],"c":[]}' })))
      .toEqual({ b: ["ok"] });
  });
});
