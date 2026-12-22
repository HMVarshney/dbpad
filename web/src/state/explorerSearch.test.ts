import { describe, expect, it } from "vitest";
import {
  loadPersistedSearches, savePersistedSearches, SEARCH_STORAGE_KEY, withoutSearch, withSearchPatch,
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
