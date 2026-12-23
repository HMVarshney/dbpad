import { describe, expect, it } from "vitest";
import type { ColumnCondition } from "../components/columnFilters";
import {
  migratePersistedTabs, nextConsoleTitle, resultTabsToDrop, statementKey, tableTabLabels, tableTabTooltip,
  type LegacyColumnFilter, type PersistedTab, type PersistedTableSpec, type ResultTabSummary,
} from "./tabModel";

describe("tab titles", () => {
  it("numbers consoles after the highest one in use", () => {
    expect(nextConsoleTitle([])).toBe("console 1");
    expect(nextConsoleTitle(["console 1", "orders DDL", "console 4"])).toBe("console 5");
  });

  const tab = (id: string, profileId: string, database: string, schema: string, name: string) => ({ id, profileId, database, table: { schema, name } });
  const profileName = (profileId: string) => `conn-${profileId}`;

  it("uses the bare table name when it is unique", () => {
    expect([...tableTabLabels([tab("1", "p", "db", "public", "orders"), tab("2", "p", "db", "public", "users")], profileName)])
      .toEqual([["1", "orders"], ["2", "users"]]);
  });
  it("appends the schema when two tabs share a name", () => {
    const labels = tableTabLabels([tab("1", "p", "db", "public", "orders"), tab("2", "p", "db", "archive", "orders"), tab("3", "p", "db", "public", "users")], profileName);
    expect(labels.get("1")).toBe("orders (public)");
    expect(labels.get("2")).toBe("orders (archive)");
    expect(labels.get("3")).toBe("users");
  });
  it("appends the database, then the connection, then a counter", () => {
    const byDatabase = tableTabLabels([tab("1", "p", "db1", "public", "orders"), tab("2", "p", "db2", "public", "orders")], profileName);
    expect(byDatabase.get("1")).toBe("orders (public · db1)");
    expect(byDatabase.get("2")).toBe("orders (public · db2)");
    const byConnection = tableTabLabels([tab("1", "a", "db", "public", "orders"), tab("2", "b", "db", "public", "orders")], profileName);
    expect(byConnection.get("1")).toBe("orders (public · db · conn-a)");
    const identical = tableTabLabels([tab("1", "a", "db", "public", "orders"), tab("2", "a", "db", "public", "orders")], profileName);
    expect([identical.get("1"), identical.get("2")]).toEqual(["orders", "orders (2)"]);
  });
  it("describes the tab as connection · database · schema.table", () => {
    expect(tableTabTooltip("prod", "app", { schema: "public", name: "routing_rules" })).toBe("prod · app · public.routing_rules");
  });
});

describe("migratePersistedTabs", () => {
  it("turns old tabs (no kind) into consoles numbered per connection and keeps DDL titles", () => {
    const oldTabs: PersistedTab[] = [
      { id: "1", profileId: "a", database: "d", title: "Prod" },
      { id: "2", profileId: "b", database: "d", title: "Staging" },
      { id: "3", profileId: "a", database: "d", title: "orders DDL" },
      { id: "4", profileId: "a", database: "d", title: "Prod" },
    ];
    expect(migratePersistedTabs(oldTabs).map((tab) => [tab.id, tab.kind, tab.title])).toEqual([
      ["1", "console", "console 1"], ["2", "console", "console 1"], ["3", "console", "orders DDL"], ["4", "console", "console 2"],
    ]);
  });
  it("leaves tabs that already have a kind alone", () => {
    const table = { objectKind: "table" as const, schema: "public", name: "t", where: "a = 1", orderBy: "a" };
    const tabs: PersistedTab[] = [
      { id: "1", profileId: "a", database: "d", title: "console 3", kind: "console" },
      { id: "2", profileId: "a", database: "d", title: "t", kind: "table", table },
    ];
    expect(migratePersistedTabs(tabs)).toEqual(tabs);
  });
  describe("column filter chips of older versions", () => {
    const legacyTableTab = (table: Partial<PersistedTableSpec>, profileId = "a"): PersistedTab => ({
      id: "t", profileId, database: "d", title: "orders", kind: "table",
      table: { objectKind: "table", schema: "public", name: "orders", where: "", orderBy: "", ...table },
    });
    const chip = (columnName: string, columnType: string, condition: ColumnCondition, columnIndex = 0): LegacyColumnFilter => (
      { columnIndex, columnName, columnType, condition }
    );

    it("become WHERE text ANDed after the existing text, and the field is dropped", () => {
      const [migrated] = migratePersistedTabs([legacyTableTab({
        where: "status = 'open'",
        columnFilters: [
          chip("user_id", "int8", { operator: "=", value: "5" }),
          chip("note", "text", { operator: "contains", value: "it's" }, 1),
          chip("region", "text", { operator: "in", values: ["eu", "us"], includeNull: true }, 2),
          chip("deleted_at", "timestamptz", { operator: "isNull" }, 3),
        ],
      })]);
      expect(migrated.table).toEqual({
        objectKind: "table", schema: "public", name: "orders", orderBy: "",
        where: `status = 'open' AND "user_id" = 5 AND "note"::text ILIKE '%it''s%' AND ("region" IN ('eu', 'us') OR "region" IS NULL) AND "deleted_at" IS NULL`,
      });
      expect(migrated.table).not.toHaveProperty("columnFilters");
    });
    it("start the WHERE text when there was none", () => {
      const [migrated] = migratePersistedTabs([legacyTableTab({ columnFilters: [chip("id", "int4", { operator: ">", value: "3" })] })]);
      expect(migrated.table?.where).toBe(`"id" > 3`);
    });
    it("parenthesize an existing top-level OR", () => {
      const [migrated] = migratePersistedTabs([legacyTableTab({
        where: "a = 1 OR b = 2", columnFilters: [chip("id", "int4", { operator: "=", value: "3" })],
      })]);
      expect(migrated.table?.where).toBe(`(a = 1 OR b = 2) AND "id" = 3`);
    });
    it("use the connection's dialect for ClickHouse tabs", () => {
      const [migrated] = migratePersistedTabs([legacyTableTab({
        where: "x > 1",
        columnFilters: [
          chip("name", "String", { operator: "=", value: "it's \\ x" }),
          chip("n", "UInt64", { operator: "in", values: ["1", "2"], includeNull: false }, 1),
          chip("s", "String", { operator: "startsWith", value: "ab" }, 2),
          chip("m", "Map(String, String)", { operator: "=", value: '{"k":"it\'s"}' }, 3),
        ],
      }, "ch")], (profileId) => (profileId === "ch" ? "clickhouse" : "postgres"));
      expect(migrated.table?.where).toBe(
        "x > 1 AND `name` = 'it\\'s \\\\ x' AND `n` IN (1, 2) AND toString(`s`) LIKE 'ab%' AND `m` = {'k':'it\\'s'}",
      );
    });
    it("skip a chip that selects nothing", () => {
      const [migrated] = migratePersistedTabs([legacyTableTab({
        where: "a = 1", columnFilters: [chip("id", "int4", { operator: "in", values: [], includeNull: false })],
      })]);
      expect(migrated.table?.where).toBe("a = 1");
    });
    it("neutralize hostile chip values", () => {
      const [migrated] = migratePersistedTabs([legacyTableTab({
        columnFilters: [chip("name", "text", { operator: "=", value: "'); DROP TABLE x; --" })],
      })]);
      expect(migrated.table?.where).toBe(`"name" = '''); DROP TABLE x; --'`);
    });
    it("drop an empty chip list without changing the WHERE text", () => {
      const [migrated] = migratePersistedTabs([legacyTableTab({ where: "a = 1", columnFilters: [] })]);
      expect(migrated.table).toEqual({ objectKind: "table", schema: "public", name: "orders", where: "a = 1", orderBy: "" });
    });
    it("run once: a migrated tab is unchanged by another pass", () => {
      const once = migratePersistedTabs([legacyTableTab({ columnFilters: [chip("id", "int4", { operator: "=", value: "3" })] })]);
      expect(migratePersistedTabs(once)).toEqual(once);
    });
    it("wait while the connection (and so the dialect) is unknown", () => {
      const tabs = [legacyTableTab({ columnFilters: [chip("id", "int4", { operator: "=", value: "3" })] })];
      expect(migratePersistedTabs(tabs, () => undefined)).toEqual(tabs);
      const [migrated] = migratePersistedTabs(tabs, () => "postgres");
      expect(migrated.table?.where).toBe(`"id" = 3`);
    });
    it("leave tabs without chips untouched", () => {
      const tabs = [legacyTableTab({ where: "a = 1", orderBy: "id" })];
      expect(migratePersistedTabs(tabs)).toEqual(tabs);
    });
  });
  it("keeps Redis key tabs", () => {
    const tabs: PersistedTab[] = [
      { id: "1", profileId: "r", database: "0", title: "user:1:profile", kind: "redisKey", redisKey: { key: "user:1:profile" } },
    ];
    expect(migratePersistedTabs(tabs)).toEqual(tabs);
  });
});

describe("resultTabsToDrop", () => {
  const result = (id: string, extra: Partial<ResultTabSummary> = {}): ResultTabSummary => ({ id, pinned: false, running: false, pendingChanges: 0, cells: 0, ...extra });
  it("keeps everything up to the limit and drops the oldest beyond it", () => {
    const results = ["a", "b", "c", "d"].map((id) => result(id));
    expect(resultTabsToDrop(results, "d", 4)).toEqual([]);
    expect(resultTabsToDrop(results, "d", 2)).toEqual(["a", "b"]);
  });
  it("never drops pinned, running, edited or the newest tab, and pinned ones do not count", () => {
    const results = [result("pinned", { pinned: true }), result("edited", { pendingChanges: 2 }), result("busy", { running: true }),
      result("old"), result("new")];
    expect(resultTabsToDrop(results, "new", 1)).toEqual(["old"]);
    expect(resultTabsToDrop([result("p1", { pinned: true }), result("p2", { pinned: true }), result("x")], "x", 1)).toEqual([]);
  });
  it("drops the oldest results when they hold too many cells together, however few there are", () => {
    const results = ["a", "b", "c", "d"].map((id) => result(id, { cells: 40 }));
    expect(resultTabsToDrop(results, "d", 10, 160)).toEqual([]);
    expect(resultTabsToDrop(results, "d", 10, 100)).toEqual(["a", "b"]);
  });
  it("keeps the previous result however big it is, and spares empty, pinned and edited ones", () => {
    expect(resultTabsToDrop([result("big", { cells: 500 }), result("new")], "new", 10, 100)).toEqual([]);
    const results = [result("empty"), result("pinned", { cells: 500, pinned: true }), result("edited", { cells: 90, pendingChanges: 1 }),
      result("old", { cells: 90 }), result("previous", { cells: 90 }), result("new")];
    expect(resultTabsToDrop(results, "new", 10, 100)).toEqual(["old"]);
  });
});

describe("statementKey", () => {
  it("ignores surrounding whitespace and trailing semicolons only", () => {
    expect(statementKey("  select 1 ;\n")).toBe(statementKey("select 1"));
    expect(statementKey("select 1;;")).toBe("select 1");
    expect(statementKey("select 'a  b'")).not.toBe(statementKey("select 'a b'"));
    expect(statementKey("select 1")).not.toBe(statementKey("select 2"));
  });
});
