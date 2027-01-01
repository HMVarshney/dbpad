import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Profile } from "../types";

const world = vi.hoisted(() => ({
  searches: [] as { profileId: string; database: string | undefined; savedOnly: boolean | undefined }[],
  selections: {} as Record<string, { all: boolean; names: string[] }>,
  tab: undefined as { profileId: string; database: string } | undefined,
  failing: [] as string[],
}));

vi.mock("./store", async () => {
  const { signal } = await import("@preact/signals");
  return {
    activeTab: () => world.tab,
    profiles: signal([
      { id: "ch", name: "CH", kind: "clickhouse", database: "main", aiAccess: true },
      { id: "pg", name: "PG", kind: "postgres", database: "empty", aiAccess: true },
      { id: "closed", name: "Closed", kind: "postgres", database: "app", aiAccess: false },
      { id: "redis", name: "Redis", kind: "redis", database: "", aiAccess: true },
    ]),
  };
});
vi.mock("./explorer", () => ({
  loadDatabases: () => Promise.resolve(),
  currentIndexScope: () => ({ all: false, names: ["main"] }),
  databaseSelections: { peek: () => world.selections },
  knownDatabaseInfos: (profileId: string) => (profileId === "pg" ? ["empty", "shop", "billing"] : ["main"]).map((name) => ({ name, isDefault: name === "empty" })),
}));
vi.mock("./explorerSearch", () => ({ SEARCH_BUILD_POLL_MS: 1 }));
vi.mock("../api", () => ({
  searchObjects: (profileId: string, query: string, database: string | undefined, _scope: unknown, _signal: unknown, options?: { savedOnly?: boolean }) => {
    world.searches.push({ profileId, database, savedOnly: options?.savedOnly });
    if (database && world.failing.includes(database)) return Promise.reject(new Error("no such database"));
    const names = profileId === "ch" ? [`old_${query}`, `very_old_${query}`] : database === "empty" ? [] : [query];
    return Promise.resolve({ truncated: false, results: names.map((name) => ({ database: database ?? "main", schema: profileId === "ch" ? "main" : "public", kind: "table", name })) });
  },
}));

const { connectionsWithoutAccess, mentionConnections, rankedMatches, resolveMentions, searchTables } = await import("./chatMentionSearch");
const signal = new AbortController().signal;
const profile = (profileId: string) => mentionConnections().find((candidate) => candidate.id === profileId) as Profile;

beforeEach(() => Object.assign(world, { searches: [], selections: { pg: { all: false, names: ["empty", "shop", "billing"] } }, tab: undefined, failing: [] }));

describe("searching for # mentions", () => {
  it("covers the connections with AI access, the open one first", () => {
    expect(mentionConnections().map((candidate) => candidate.id)).toEqual(["ch", "pg"]);
    world.tab = { profileId: "pg", database: "shop" };
    expect(mentionConnections().map((candidate) => candidate.id)).toEqual(["pg", "ch"]);
    expect(connectionsWithoutAccess()).toEqual(["Closed"]);
  });

  it("searches every selected Postgres database, not only the default one", async () => {
    world.tab = { profileId: "pg", database: "billing" };
    const found = await searchTables(profile("pg"), "orders", signal);
    expect(found.searched).toEqual(["billing", "empty", "shop"]);
    expect(found.matches.map((match) => match.table.database)).toEqual(["billing", "shop"]);
  });

  it("keeps the other databases when one fails", async () => {
    world.failing = ["shop"];
    const found = await searchTables(profile("pg"), "orders", signal);
    expect(found.matches.map((match) => match.table.database)).toEqual(["billing"]);
    expect(found.problem).toContain("shop");
    world.failing = ["empty", "shop", "billing"];
    await expect(searchTables(profile("pg"), "orders", signal)).rejects.toThrow("no such database");
  });

  it("never lets ClickHouse read missing names, and ranks its weaker matches below", async () => {
    const both = await Promise.all([searchTables(profile("ch"), "orders", signal), searchTables(profile("pg"), "orders", signal)]);
    expect(rankedMatches(both, "orders").map((match) => match.table.profileId)).toEqual(["pg", "pg", "ch", "ch"]);
    expect(world.searches.every((search) => search.savedOnly)).toBe(true);
    const [mention] = await resolveMentions("count #orders", []);
    expect(mention.tables.map((table) => table.database)).toEqual(["shop", "billing"]);
  });
});
