import { describe, expect, it } from "vitest";
import { indexRefreshPath, searchPath } from "./api";

const queryOf = (path: string): URLSearchParams => new URLSearchParams(path.split("?")[1] ?? "");

describe("explorer request scope", () => {
  it("sends the selected databases with a search", () => {
    const path = searchPath("ch-1", "events", undefined, { all: false, names: ["default", "db_007"] });
    expect(path.startsWith("api/profiles/ch-1/search?")).toBe(true);
    const query = queryOf(path);
    expect(query.get("q")).toBe("events");
    expect(query.get("databases")).toBe("default,db_007");
    expect(query.has("allDatabases")).toBe(false);
  });

  it("sends allDatabases=1 (and no list) when All databases is selected", () => {
    const query = queryOf(searchPath("ch-1", "events", undefined, { all: true, names: [] }));
    expect(query.get("allDatabases")).toBe("1");
    expect(query.has("databases")).toBe(false);
  });

  it("keeps the Postgres database filter and sends no scope when there is none", () => {
    const query = queryOf(searchPath("pg-1", "users", "analytics", undefined));
    expect(query.get("database")).toBe("analytics");
    expect(query.has("databases")).toBe(false);
    expect(query.has("allDatabases")).toBe(false);
  });

  it("scopes an index refresh to the selected databases", () => {
    expect(queryOf(indexRefreshPath("ch-1", { all: false, names: ["a", "b"] })).get("databases")).toBe("a,b");
    expect(queryOf(indexRefreshPath("ch-1", { all: true, names: [] })).get("allDatabases")).toBe("1");
    expect(indexRefreshPath("pg-1", undefined)).toBe("api/profiles/pg-1/index/refresh");
  });
});
