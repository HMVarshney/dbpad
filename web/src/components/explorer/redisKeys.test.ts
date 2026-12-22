import { describe, expect, it } from "vitest";
import type { RedisKeyInfo } from "../../types";
import {
  buildRedisKeyTree, defaultRedisDatabaseIndex, globPatternForSearch, mergeRedisKeyPages, redisDatabaseEntries,
} from "./redisKeys";
import { flattenExplorer, type ExplorerDataReader, type ExplorerRow } from "./flatten";

const keyInfo = (key: string, type = "string", ttlMs = -1): RedisKeyInfo => ({ key, type, ttlMs });

describe("buildRedisKeyTree", () => {
  it("groups keys into folders by the colon and counts keys at every depth", () => {
    const tree = buildRedisKeyTree([keyInfo("user:1:profile", "hash"), keyInfo("user:2:profile", "hash"), keyInfo("user:1:prefs"), keyInfo("greeting")]);
    expect(tree.keyCount).toBe(4);
    expect(tree.folders.map((folder) => [folder.name, folder.keyCount])).toEqual([["user", 3]]);
    const userFolder = tree.folders[0];
    expect(userFolder.prefix).toBe("user:");
    expect(userFolder.folders.map((folder) => [folder.prefix, folder.keyCount])).toEqual([["user:1:", 2], ["user:2:", 1]]);
    expect(userFolder.folders[0].leaves.map((leaf) => leaf.name)).toEqual(["prefs", "profile"]);
    expect(tree.leaves.map((leaf) => leaf.name)).toEqual(["greeting"]);
  });

  it("sorts folders before leaves and numbers naturally", () => {
    const tree = buildRedisKeyTree([keyInfo("user:10:a"), keyInfo("user:2:a"), keyInfo("user:1:a"), keyInfo("zeta"), keyInfo("alpha"), keyInfo("tags:1")]);
    expect(tree.folders.map((folder) => folder.name)).toEqual(["tags", "user"]);
    expect(tree.leaves.map((leaf) => leaf.name)).toEqual(["alpha", "zeta"]);
    const userFolder = tree.folders.find((folder) => folder.name === "user");
    expect(userFolder?.folders.map((folder) => folder.name)).toEqual(["1", "2", "10"]);
  });

  it("keeps a key that is also a prefix as a leaf next to a folder of the same name", () => {
    const tree = buildRedisKeyTree([keyInfo("user:1"), keyInfo("user:1:profile", "hash")]);
    const userFolder = tree.folders[0];
    expect(userFolder.leaves.map((leaf) => leaf.keyInfo.key)).toEqual(["user:1"]);
    expect(userFolder.folders.map((folder) => folder.prefix)).toEqual(["user:1:"]);
  });

  it("handles empty segments and a trailing colon", () => {
    const tree = buildRedisKeyTree([keyInfo("a::b"), keyInfo("a:"), keyInfo(":x")]);
    const folderA = tree.folders.find((folder) => folder.name === "a");
    expect(folderA?.leaves.map((leaf) => leaf.keyInfo.key)).toEqual(["a:"]);
    expect(folderA?.folders.map((folder) => folder.prefix)).toEqual(["a::"]);
    const emptyFolder = tree.folders.find((folder) => folder.prefix === ":");
    expect(emptyFolder?.leaves.map((leaf) => leaf.name)).toEqual(["x"]);
  });

  it("ignores a key that appears twice", () => {
    const tree = buildRedisKeyTree([keyInfo("a:b"), keyInfo("a:b")]);
    expect(tree.keyCount).toBe(1);
    expect(tree.folders[0].leaves).toHaveLength(1);
  });

  it("is cached per keys array", () => {
    const keys = [keyInfo("a:b")];
    expect(buildRedisKeyTree(keys)).toBe(buildRedisKeyTree(keys));
    expect(buildRedisKeyTree([...keys])).not.toBe(buildRedisKeyTree(keys));
  });
});

describe("mergeRedisKeyPages", () => {
  it("appends new keys and drops the ones already loaded", () => {
    const merged = mergeRedisKeyPages([keyInfo("a"), keyInfo("b")], [keyInfo("b"), keyInfo("c"), keyInfo("c")]);
    expect(merged.map((entry) => entry.key)).toEqual(["a", "b", "c"]);
  });
});

describe("globPatternForSearch", () => {
  it("wraps text without glob characters", () => {
    expect(globPatternForSearch("user")).toBe("*user*");
    expect(globPatternForSearch("  user:1 ")).toBe("*user:1*");
  });
  it("keeps text that already has a glob character", () => {
    expect(globPatternForSearch("user:*")).toBe("user:*");
    expect(globPatternForSearch("user:?:profile")).toBe("user:?:profile");
    expect(globPatternForSearch("user:[12]")).toBe("user:[12]");
  });
  it("matches everything for blank text", () => {
    expect(globPatternForSearch("   ")).toBe("*");
  });
});

describe("redisDatabaseEntries", () => {
  it("adds the default index when it has no keys and sorts by index", () => {
    expect(redisDatabaseEntries([{ index: 2, keys: 50 }, { index: 0, keys: 10 }], 5)).toEqual([
      { index: 0, keys: 10 }, { index: 2, keys: 50 }, { index: 5, keys: 0 },
    ]);
  });
  it("does not duplicate the default index", () => {
    expect(redisDatabaseEntries([{ index: 0, keys: 10 }], 0)).toEqual([{ index: 0, keys: 10 }]);
  });
  it("reads the default index from the profile's text", () => {
    expect(defaultRedisDatabaseIndex("3")).toBe(3);
    expect(defaultRedisDatabaseIndex("")).toBe(0);
    expect(defaultRedisDatabaseIndex("x")).toBe(0);
    expect(defaultRedisDatabaseIndex(undefined)).toBe(0);
  });
});

describe("flattenExplorer for a Redis connection", () => {
  const redisProfile = { id: "r1", kind: "redis" as const, name: "Local Redis", database: "0" };
  const connectionKeyText = ["c", "r1"].join("\u001f");
  const databaseKeyText = ["d", "r1", "0"].join("\u001f");
  const folderKeyText = (prefix: string) => ["rf", "r1", "0", prefix].join("\u001f");

  function reader(keys: RedisKeyInfo[], done: boolean, more?: { status: "loading" } | { status: "error"; message: string }): ExplorerDataReader {
    return {
      databases: () => undefined, schemas: () => undefined, objects: () => undefined, description: () => undefined,
      redisDatabases: () => ({ status: "loaded", value: { databases: [{ index: 0, keys: 3000, expires: 0 }, { index: 2, keys: 50, expires: 0 }], count: 16 } }),
      redisKeys: (_profileId, databaseIndex) => (databaseIndex === "0"
        ? { status: "loaded", value: { keys, cursor: done ? "0" : "77", done, more } } : undefined),
    };
  }
  const flatten = (expanded: string[], data: ExplorerDataReader): ExplorerRow[] => flattenExplorer({
    profiles: [redisProfile], expanded: new Set(expanded), data,
  });
  const summary = (rows: ExplorerRow[]) => rows.map((row) => `${row.depth}:${row.type}`);

  it("shows a collapsed connection as one row", () => {
    expect(flatten([], reader([], true))).toMatchObject([{ type: "connection", expandable: true, expanded: false }]);
  }); 

  it("lists the databases with their key counts and the default index", () => {
    const rows = flatten([connectionKeyText], reader([], true));
    const databaseRows = rows.filter((row) => row.type === "database");
    expect(databaseRows.map((row) => row.type === "database" && [row.displayName, row.redisKeyCount, row.isDefault])).toEqual([
      ["db0", 3000, true], ["db2", 50, false],
    ]);
  });

  it("shows folders, leaves and a Load more row for an unfinished scan", () => {
    const keys = [keyInfo("user:1:profile", "hash", 90_000), keyInfo("user:2:profile", "hash"), keyInfo("greeting")];
    const rows = flatten([connectionKeyText, databaseKeyText], reader(keys, false));
    expect(summary(rows)).toEqual(["0:connection", "1:database", "2:redisFolder", "2:redisKey", "2:redisMore", "1:database"]);
    expect(rows[2]).toMatchObject({ type: "redisFolder", name: "user", keyCount: 2, expanded: false });
    expect(rows[4]).toMatchObject({ type: "redisMore", loadedCount: 3, totalCount: 3000, status: "idle" });
  });

  it("expands a folder into its subfolders and leaves, and omits Load more when the scan is done", () => {
    const keys = [keyInfo("user:1:profile", "hash", 90_000), keyInfo("user:2:profile", "hash")];
    const rows = flatten([connectionKeyText, databaseKeyText, folderKeyText("user:"), folderKeyText("user:1:")], reader(keys, true));
    expect(summary(rows)).toEqual([
      "0:connection", "1:database", "2:redisFolder", "3:redisFolder", "4:redisKey", "3:redisFolder", "1:database",
    ]);
    expect(rows[4]).toMatchObject({ type: "redisKey", name: "profile", keyInfo: { key: "user:1:profile", ttlMs: 90_000 } });
  });

  it("reports the state of a running or failed Load more", () => {
    const keys = [keyInfo("a")];
    const loadingRow = flatten([connectionKeyText, databaseKeyText], reader(keys, false, { status: "loading" })).find((row) => row.type === "redisMore");
    expect(loadingRow).toMatchObject({ status: "loading" });
    const failedRow = flatten([connectionKeyText, databaseKeyText], reader(keys, false, { status: "error", message: "boom" })).find((row) => row.type === "redisMore");
    expect(failedRow).toMatchObject({ status: "error", message: "boom" });
  });

  it("shows a note for an empty database", () => {
    const rows = flatten([connectionKeyText, databaseKeyText], reader([], true));
    expect(rows[2]).toMatchObject({ type: "status", statusKind: "note" });
  });
});
