import { describe, expect, it } from "vitest";
import type { ObjectDescription, ObjectsResult, SchemaObject } from "../../types";
import {
  connectionKey, connectionSectionOf, consolesKey, databaseKey, flattenConsoles, flattenExplorer, groupKey, objectKey, schemaKey, subgroupKey,
  type ExplorerDataReader, type ExplorerRow, type Loadable,
} from "./flatten";

interface FakeData {
  databases?: Loadable<{ databases: { name: string; isDefault: boolean }[]; cachedAt?: string }>;
  schemas?: Record<string, Loadable<{ schemas: { name: string; counts?: Record<string, number> }[] }>>;
  objects?: Record<string, Loadable<ObjectsResult>>;
  descriptions?: Record<string, Loadable<ObjectDescription>>;
}

function reader(fake: FakeData): ExplorerDataReader {
  return {
    databases: () => fake.databases,
    schemas: (_profileId, database) => fake.schemas?.[database],
    objects: (_profileId, database, schema) => fake.objects?.[`${database}|${schema}`],
    description: (identityKey) => fake.descriptions?.[identityKey],
  };
}

const POSTGRES = { id: "pg", kind: "postgres" as const, name: "PG" };
const CLICKHOUSE = { id: "ch", kind: "clickhouse" as const, name: "CH" };

const table = (name: string, extra: Partial<SchemaObject> = {}): SchemaObject => ({ kind: "table", name, ...extra });
const loaded = <Value>(value: Value): Loadable<Value> => ({ status: "loaded", value });

function labels(rows: ExplorerRow[]): string[] {
  return rows.map((row) => {
    const name = row.type === "object" ? row.object.name : row.type === "group" ? row.label
      : row.type === "database" ? row.database : row.type === "schema" ? row.schema
      : row.type === "column" ? row.column.name : row.type === "connection" ? row.profileId
      : row.type === "subgroup" ? row.label : row.type === "status" ? row.message
      : row.type === "consoles" ? row.profileId : row.type === "console" ? row.console.name
      : row.type === "detail" ? row.label : "?";
    return `${"  ".repeat(row.depth)}${row.type}:${name}`;
  });
}

const publicSchemaObjects = loaded<ObjectsResult>({
  truncated: false,
  schemas: [{
    name: "public",
    objects: [
      table("events", { kind: "partitioned_table" }),
      table("events_2026_01", { kind: "partition", parent: "events", parentSchema: "public" }),
      table("events_2026_02", { kind: "partition", parent: "events", parentSchema: "public" }),
      table("orphan_part", { kind: "partition", parent: "elsewhere", parentSchema: "other" }),
      table("users"),
      { kind: "view", name: "active_users" },
      { kind: "function", name: "add", arguments: "a integer, b integer", returns: "integer" },
    ],
  }],
});

const baseData: FakeData = {
  databases: loaded({ databases: [{ name: "analytics", isDefault: false }, { name: "app", isDefault: true }] }),
  schemas: { app: loaded({ schemas: [{ name: "public", counts: { table: 3, view: 1 } }, { name: "empty" }] }) },
  objects: { "app|public": publicSchemaObjects },
};

describe("flattenExplorer (Postgres)", () => {
  it("shows only the connection while collapsed", () => {
    const rows = flattenExplorer({ profiles: [POSTGRES], expanded: new Set(), data: reader(baseData) });
    expect(labels(rows)).toEqual(["connection:pg"]);
  });

  it("lists databases with the default first, collapsed", () => {
    const rows = flattenExplorer({ profiles: [POSTGRES], expanded: new Set([connectionKey("pg")]), data: reader(baseData) });
    expect(labels(rows)).toEqual(["connection:pg", "  database:app", "  database:analytics"]);
  });

  it("shows a loading status before the data arrives and an error with a reload target", () => {
    const expanded = new Set([connectionKey("pg")]);
    const loading = flattenExplorer({ profiles: [POSTGRES], expanded, data: reader({}) });
    expect(loading[1]).toMatchObject({ type: "status", statusKind: "loading" });
    const failed = flattenExplorer({
      profiles: [POSTGRES], expanded, data: reader({ databases: { status: "error", message: "502 boom" } }),
    });
    expect(failed[1]).toMatchObject({ type: "status", statusKind: "error", message: "502 boom", reload: { type: "databases", profileId: "pg" } });
  });

  it("expands database -> schemas -> groups, hiding empty groups and nesting partitions", () => {
    const expanded = new Set([
      connectionKey("pg"), databaseKey("pg", "app"), schemaKey("pg", "app", "public"),
      groupKey(schemaKey("pg", "app", "public"), "tables"),
      groupKey(schemaKey("pg", "app", "public"), "functions"),
    ]);
    const rows = flattenExplorer({ profiles: [POSTGRES], expanded, data: reader(baseData) });
    expect(labels(rows)).toEqual([
      "connection:pg",
      "  database:app",
      "    schema:public",
      "      group:Tables",
      "        object:events",
      "        object:orphan_part",
      "        object:users",
      "      group:Views",
      "      group:Functions",
      "        object:add",
      "    schema:empty",
      "  database:analytics",
    ]);
    // schema "empty" is listed after "public"
    expect(rows.some((row) => row.type === "schema" && row.schema === "empty")).toBe(true);
    // groups with no objects (Procedures, Types, ...) are not rendered
    expect(rows.filter((row) => row.type === "group").map((row) => (row as { label: string }).label)).toEqual(["Tables", "Views", "Functions"]);
  });

  it("nests partitions under their partitioned table only when it is expanded", () => {
    const tablesGroup = groupKey(schemaKey("pg", "app", "public"), "tables");
    const base = [connectionKey("pg"), databaseKey("pg", "app"), schemaKey("pg", "app", "public"), tablesGroup];
    const collapsed = flattenExplorer({ profiles: [POSTGRES], expanded: new Set(base), data: reader(baseData) });
    expect(collapsed.filter((row) => row.type === "object").map((row) => (row as { object: SchemaObject }).object.name))
      .toEqual(["events", "orphan_part", "users"]);

    const eventsKey = objectKey("pg", "app", "public", { kind: "partitioned_table", name: "events" });
    const expanded = flattenExplorer({
      profiles: [POSTGRES], expanded: new Set([...base, eventsKey]), data: reader(baseData),
    });
    const eventsIndex = expanded.findIndex((row) => row.key === eventsKey);
    expect(expanded[eventsIndex + 1]).toMatchObject({ type: "object", depth: expanded[eventsIndex].depth + 1 });
    const partitionRows = expanded.filter((row) => row.type === "object" && row.object.kind === "partition" && row.depth === expanded[eventsIndex].depth + 1);
    expect(partitionRows.map((row) => (row as { object: SchemaObject }).object.name)).toEqual(["events_2026_01", "events_2026_02"]);
    // an orphaned partition (parent in another schema) stays in the group
    expect(expanded.some((row) => row.type === "object" && row.object.name === "orphan_part" && row.depth === expanded[eventsIndex].depth)).toBe(true);
  });

  it("shows columns then non-empty sub-groups of an expanded table, and expands sub-groups", () => {
    const tablesGroup = groupKey(schemaKey("pg", "app", "public"), "tables");
    const usersKey = objectKey("pg", "app", "public", { kind: "table", name: "users" });
    const description: ObjectDescription = {
      kind: "table", schema: "public", name: "users",
      columns: [
        { name: "id", type: "bigint", nullable: false, ordinal: 1, isPrimaryKey: true },
        { name: "name", type: "text", nullable: true, ordinal: 2, isPrimaryKey: false },
      ],
      indexes: [{ name: "users_pkey", definition: "CREATE UNIQUE INDEX ...", unique: true, primary: true, backsConstraint: true }],
      constraints: [{ name: "users_pkey", type: "primary_key", definition: "PRIMARY KEY (id)", validated: true }],
      triggers: [], foreignKeys: [],
    };
    const data = { ...baseData, descriptions: { [usersKey]: loaded(description) } };
    const expanded = new Set([
      connectionKey("pg"), databaseKey("pg", "app"), schemaKey("pg", "app", "public"), tablesGroup, usersKey,
      subgroupKey(usersKey, "indexes"),
    ]);
    const rows = flattenExplorer({ profiles: [POSTGRES], expanded, data: reader(data) });
    const usersIndex = rows.findIndex((row) => row.key === usersKey);
    expect(labels(rows.slice(usersIndex, usersIndex + 6))).toEqual([
      "        object:users", "          column:id", "          column:name",
      "          subgroup:Keys", "          subgroup:Indexes", "            detail:users_pkey",
    ]);
    // Triggers is empty so it is hidden; Constraints (check/exclusion) is empty too
    expect(rows.filter((row) => row.type === "subgroup").map((row) => (row as { label: string }).label)).toEqual(["Keys", "Indexes"]);
  });

  it("notes when a listing is truncated", () => {
    const truncated = loaded<ObjectsResult>({ truncated: true, schemas: [{ name: "public", objects: [table("a"), table("b")] }] });
    const expanded = new Set([connectionKey("pg"), databaseKey("pg", "app"), schemaKey("pg", "app", "public")]);
    const rows = flattenExplorer({
      profiles: [POSTGRES], expanded, data: reader({ ...baseData, objects: { "app|public": truncated } }),
    });
    expect(rows.find((row) => row.type === "status")).toMatchObject({ statusKind: "note", message: "showing first 2", depth: 3, reload: { type: "allObjects", database: "app", schema: "public" } });
  });

  it("handles 20,000 tables quickly", () => {
    const manyTables = loaded<ObjectsResult>({
      truncated: false,
      schemas: [{ name: "public", objects: Array.from({ length: 20000 }, (_, index) => table(`t_${index}`)) }],
    });
    const tablesGroup = groupKey(schemaKey("pg", "app", "public"), "tables");
    const expanded = new Set([connectionKey("pg"), databaseKey("pg", "app"), schemaKey("pg", "app", "public"), tablesGroup]);
    const startedAt = performance.now();
    const rows = flattenExplorer({ profiles: [POSTGRES], expanded, data: reader({ ...baseData, objects: { "app|public": manyTables } }) });
    flattenExplorer({ profiles: [POSTGRES], expanded, data: reader({ ...baseData, objects: { "app|public": manyTables } }) });
    expect(rows.filter((row) => row.type === "object")).toHaveLength(20000);
    expect(performance.now() - startedAt).toBeLessThan(500);
  });
});

describe("flattenExplorer (ClickHouse)", () => {
  const chObjects = loaded<ObjectsResult>({
    truncated: false,
    schemas: [
      { name: "default", objects: [table("events"), { kind: "view", name: "v" }, { kind: "dictionary", name: "dict" }] },
      { name: "", global: true, objects: [{ kind: "function", name: "my_udf" }] },
    ],
  });
  const data: FakeData = {
    databases: loaded({ databases: [{ name: "default", isDefault: true }] }),
    objects: { "default|": chObjects },
  };

  it("lists kind groups straight under the database, hides empty ones, and adds the global Functions node", () => {
    const expanded = new Set([connectionKey("ch"), databaseKey("ch", "default"), groupKey(connectionKey("ch"), "functions")]);
    const rows = flattenExplorer({ profiles: [CLICKHOUSE], expanded, data: reader(data) });
    expect(labels(rows)).toEqual([
      "connection:ch", "  database:default", "    group:Tables", "    group:Views", "    group:Dictionaries",
      "  group:Functions", "    object:my_udf",
    ]);
  });

  it("shows the engine details of a described table", () => {
    const eventsKey = objectKey("ch", "default", "default", { kind: "table", name: "events" });
    const description: ObjectDescription = {
      kind: "table", schema: "default", name: "events",
      columns: [{ name: "id", type: "UInt64", nullable: false, ordinal: 1, isPrimaryKey: false, isSortingKey: true }],
      indexes: [], constraints: [], triggers: [], foreignKeys: [],
      engine: { engine: "MergeTree", sortingKey: "id", ttl: "d + INTERVAL 1 DAY" },
    };
    const engineKey = subgroupKey(eventsKey, "engine");
    const expanded = new Set([
      connectionKey("ch"), databaseKey("ch", "default"), groupKey(databaseKey("ch", "default"), "tables"), eventsKey, engineKey,
    ]);
    const rows = flattenExplorer({ profiles: [CLICKHOUSE], expanded, data: reader({ ...data, descriptions: { [eventsKey]: loaded(description) } }) });
    const details = rows.filter((row) => row.type === "detail").map((row) => (row as { label: string }).label);
    expect(details).toEqual(["sorting key", "TTL"]);
  });
});

describe("flattenConsoles (the Consoles panel)", () => {
  const savedConsole = (id: string, name: string, database: string) => ({
    id, name, database, sizeBytes: 3, modifiedAt: "2026-12-19T10:00:00Z", lastOpenedAt: "2026-12-19T10:00:00Z",
  });
  const lists = (byProfile: Record<string, Loadable<ReturnType<typeof savedConsole>[]> | undefined>): ExplorerDataReader => ({
    ...reader(baseData), consoles: (profileId) => byProfile[profileId],
  });
  const two = [{ ...CLICKHOUSE, prod: true }, POSTGRES];

  it("keeps consoles out of the connections tree", () => {
    const rows = flattenExplorer({ profiles: [POSTGRES], expanded: new Set([connectionKey("pg")]), data: lists({ pg: loaded([savedConsole("a", "c", "")]) }) });
    expect(labels(rows)).toEqual(["connection:pg", "  database:app", "  database:analytics"]);
  });

  it("lists only connections that have consoles (prod first), collapsed with their counts", () => {
    const rows = flattenConsoles({
      profiles: two, expanded: new Set(),
      data: lists({ pg: loaded([savedConsole("a", "console_1", "app"), savedConsole("b", "console", "")]), ch: loaded([]) }),
    });
    expect(labels(rows)).toEqual(["consoles:pg"]);
    expect(rows[0]).toMatchObject({ type: "consoles", count: 2, expanded: false });
    // not loaded yet: hidden too
    expect(flattenConsoles({ profiles: two, expanded: new Set(), data: lists({}) })).toEqual([]);
  });

  it("expands a connection into its consoles, and shows a failed list so it can be retried", () => {
    const rows = flattenConsoles({
      profiles: two, expanded: new Set([consolesKey("pg"), consolesKey("ch")]),
      data: lists({ pg: loaded([savedConsole("a", "console_1", "app")]), ch: { status: "error", message: "disk gone" } }),
    });
    expect(labels(rows)).toEqual(["consoles:ch", "  status:disk gone", "consoles:pg", "  console:console_1"]);
  });
});

describe("flattenExplorer (Prod / Dev / Local sections)", () => {
  type TestProfile = { id: string; kind: "postgres"; name: string; prod?: boolean; host?: string };
  const flatten = (profiles: TestProfile[]) => flattenExplorer({ profiles, expanded: new Set(), data: reader({}) });
  const describeRows = (rows: ExplorerRow[]) => rows.map((row) => (
    row.type === "section" ? `section:${row.label}:${row.count}` : row.type === "connection" ? row.profileId : row.type));

  it("groups connections into Prod, Dev and Local, keeping each group's order; prod wins over a local host", () => {
    const rows = flatten([
      { id: "local-pg", kind: "postgres", name: "L", host: "localhost" },
      { id: "dev-db", kind: "postgres", name: "D", host: "dev.example.com" },
      { id: "prod-a", kind: "postgres", name: "PA", prod: true, host: "prod.example.com" },
      { id: "tunnel-prod", kind: "postgres", name: "TP", prod: true, host: "127.0.0.1" },
      { id: "local-ch", kind: "postgres", name: "LC", host: "127.0.0.1" },
    ]);
    expect(describeRows(rows)).toEqual([
      "section:Prod:2", "prod-a", "tunnel-prod", "section:Dev:1", "dev-db", "section:Local:2", "local-pg", "local-ch",
    ]);
  });

  it("stays flat when every connection is in the same group", () => {
    expect(describeRows(flatten([{ id: "a", kind: "postgres", name: "A", host: "h" }, { id: "b", kind: "postgres", name: "B", host: "h" }])))
      .toEqual(["a", "b"]);
    expect(describeRows(flatten([{ id: "p", kind: "postgres", name: "P", prod: true }]))).toEqual(["p"]);
  });

  it("an explicit environment beats the host guess, but prod still wins", () => {
    expect(connectionSectionOf({ host: "localhost", environment: "dev" })).toBe("dev");
    expect(connectionSectionOf({ host: "db.example.com", environment: "local" })).toBe("local");
    expect(connectionSectionOf({ host: "db.example.com", environment: "local", prod: true })).toBe("prod");
  });

  it("classifies loopback hosts", () => {
    for (const host of ["localhost", "LOCALHOST", "127.0.0.1", "::1", "[::1]", "0.0.0.0"]) expect(connectionSectionOf({ host })).toBe("local");
    for (const host of ["", "db.local.example.com", "10.0.0.5", "127.0.0.1.evil.com"]) expect(connectionSectionOf({ host })).toBe("dev");
  });
});
