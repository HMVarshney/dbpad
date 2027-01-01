// Mock of the object explorer endpoints (docs/api.md "Object explorer") with a generated catalog. Not part of the app.
// Postgres: databases [profile.database, analytics, warehouse] x schemas [public, sales, audit, bulk]; bulk has 20,000 tables.
//   Names with quotes: public."we""ird" (a double quote). `warehouse` schemas fail once per profile (502) to exercise retry.
// ClickHouse: 200 databases (default + db_001..db_199) x 1,000 tables, generated lazily; name index in memory; after
//   the index is scoped to the requested databases (`databases=a,b` / `allDatabases=1`): a search builds only the requested
//   databases that have no slice yet, POST /index/refresh rebuilds only the requested ones ("building" for up to 3 s).
//   Global UDFs: my_udf, plus_one. Backtick table default.we`ird.
// Dev endpoints: GET /dev/explorer-log (every explorer request), GET /dev/refresh-counts, GET /dev/index-log (databases each
//   index build / search touched), POST /dev/explorer-reset,
//   GET /dev/queries (bodies of /api/query), GET /dev/session-closes.
const startedAt = Date.now();
const INITIAL_CACHED_AT = new Date(startedAt - 2 * 3600 * 1000).toISOString();
const BUILD_MILLIS = 3000;

export const explorerLog = [];
export const refreshCounts = { refresh: 0, indexRefresh: 0, refreshCalls: [] };
const cachedAtByKey = new Map();

const flakyUsed = new Set();

export function resetExplorerState() {
  explorerLog.length = 0;
  refreshCounts.refresh = 0;
  refreshCounts.indexRefresh = 0;
  refreshCounts.refreshCalls.length = 0;
  cachedAtByKey.clear();
  cachedFloor = INITIAL_CACHED_AT;
  indexLog.builds.length = 0;
  indexLog.searches.length = 0;
  indexedAtByDatabase.clear();
  activeBuild = null;
  flakyUsed.clear();
}

let cachedFloor = INITIAL_CACHED_AT;
const cachedAtFor = (key) => cachedAtByKey.get(key) ?? cachedFloor;
const touchCachedAt = (key) => cachedAtByKey.set(key, new Date().toISOString());
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// ---------- Postgres catalog ----------

const KIND_ORDER = ["table", "partitioned_table", "partition", "view", "materialized_view", "foreign_table", "sequence", "function", "procedure", "aggregate", "trigger_function", "type", "dictionary"];
const pad = (value, width) => String(value).padStart(width, "0");
const postgresCache = new Map();

function sortObjects(objects) {
  return objects.sort((left, right) => KIND_ORDER.indexOf(left.kind) - KIND_ORDER.indexOf(right.kind) || (left.name < right.name ? -1 : left.name > right.name ? 1 : 0));
}

function postgresSchemaObjects(database, schema) {
  const cacheKey = `${database}|${schema}`;
  if (postgresCache.has(cacheKey)) return postgresCache.get(cacheKey);
  let objects = [];
  if (schema === "public") {
    objects = [
      { kind: "table", name: "users", estimatedRows: 120000, comment: "Application users", owner: "app" },
      { kind: "table", name: "orders", estimatedRows: 3400000 },
      { kind: "table", name: 'we"ird', estimatedRows: 12 },
      { kind: "partitioned_table", name: "events" },
      ...Array.from({ length: 12 }, (_, month) => ({ kind: "partition", name: `events_2026_${pad(month + 1, 2)}`, parent: "events", parentSchema: "public", estimatedRows: 1000 * (month + 1) })),
      { kind: "view", name: "active_users" },
      { kind: "view", name: "recent_orders" },
      { kind: "materialized_view", name: "daily_stats", estimatedRows: 365 },
      { kind: "foreign_table", name: "remote_logs" },
      { kind: "sequence", name: "users_id_seq" },
      { kind: "sequence", name: "orders_id_seq" },
      { kind: "function", name: "add", arguments: "a integer, b integer", returns: "integer" },
      { kind: "function", name: "fmt_name", arguments: "name text", returns: "text" },
      { kind: "procedure", name: "purge_old", arguments: "IN days integer" },
      { kind: "aggregate", name: "array_agg2", arguments: "anyelement" },
      { kind: "trigger_function", name: "set_updated_at", arguments: "", returns: "trigger" },
      { kind: "type", name: "mood" },
      { kind: "type", name: "address" },
    ];
  } else if (schema === "sales") {
    objects = [
      { kind: "table", name: "customers", estimatedRows: 5000 }, { kind: "table", name: "invoices", estimatedRows: 90000 },
      { kind: "view", name: "v_open_invoices" }, { kind: "function", name: "tax", arguments: "amount numeric", returns: "numeric" },
    ];
  } else if (schema === "audit") {
    objects = [{ kind: "table", name: "log_entries", estimatedRows: 800000 }, { kind: "view", name: "recent" }];
  } else if (schema === "bulk") {
    objects = Array.from({ length: 20000 }, (_, index) => ({ kind: "table", name: `bulk_${pad(index + 1, 5)}`, estimatedRows: index * 7 }));
  }
  const sorted = sortObjects(objects);
  postgresCache.set(cacheKey, sorted);
  return sorted;
}

const POSTGRES_SCHEMAS = ["public", "sales", "audit", "bulk"];

function postgresDatabases(profile) {
  return [...new Set([profile.database, "analytics", "warehouse"])];
}

function schemaCounts(database, schema) {
  const counts = {};
  for (const object of postgresSchemaObjects(database, schema)) counts[object.kind] = (counts[object.kind] ?? 0) + 1;
  return counts;
}

// ---------- ClickHouse catalog ----------

const WORDS = ["events", "users", "orders", "sessions", "clicks", "payments", "logs", "metrics", "items", "carts"];
const CLICKHOUSE_DATABASES = ["default", ...Array.from({ length: 199 }, (_, index) => `db_${pad(index + 1, 3)}`)];
const GLOBAL_FUNCTIONS = [{ kind: "function", name: "my_udf" }, { kind: "function", name: "plus_one" }];

function clickHouseTableKind(tableNumber) {
  if (tableNumber % 333 === 0) return "dictionary";
  if (tableNumber % 97 === 0) return "materialized_view";
  if (tableNumber % 50 === 0) return "view";
  return "table";
}
const clickHouseTableName = (tableNumber) => `${WORDS[tableNumber % WORDS.length]}_${tableNumber}`;

function clickHouseObjects(database) {
  const objects = Array.from({ length: 1000 }, (_, tableNumber) => {
    const kind = clickHouseTableKind(tableNumber);
    return { kind, name: clickHouseTableName(tableNumber), engine: kind === "table" ? "MergeTree" : kind === "dictionary" ? "Dictionary" : kind === "view" ? "View" : "MaterializedView" };
  });
  if (database === "default") objects.push({ kind: "table", name: "we`ird", engine: "MergeTree" });
  return sortObjects(objects);
}

let clickHouseIndex = null; // lazily built: [{ databaseNumber, database, schema, kind, name }]
function buildClickHouseIndex() {
  if (clickHouseIndex) return clickHouseIndex;
  clickHouseIndex = [];
  CLICKHOUSE_DATABASES.forEach((database, databaseNumber) => {
    for (const object of clickHouseObjects(database)) clickHouseIndex.push({ databaseNumber, database, kind: object.kind, name: object.name });
  });
  for (const userFunction of GLOBAL_FUNCTIONS) clickHouseIndex.push({ databaseNumber: -1, database: "", kind: "function", name: userFunction.name });
  return clickHouseIndex;
}

// The name index is scoped to the databases a request names (`databases=a,b` or `allDatabases=1`), like the server:
// a search builds only the requested databases that have no slice yet, a refresh rebuilds only the requested ones.
// Every build and every search records the databases it touched (GET /dev/index-log).
export const indexLog = { builds: [], searches: [] };
const indexedAtByDatabase = new Map(); // database -> ISO time its slice finished
let activeBuild = null; // { startedAt, durationMillis, databases, pending: string[] }

function requestedDatabases(url) {
  if (url.searchParams.get("allDatabases") === "1") return [...CLICKHOUSE_DATABASES];
  const names = url.searchParams.getAll("databases").flatMap((value) => value.split(",")).map((name) => name.trim()).filter(Boolean);
  return [...new Set(names)];
}

/** Finishes the databases of the running build that are due (one every `durationMillis / n`). */
function advanceBuild() {
  if (!activeBuild) return;
  const elapsed = Date.now() - activeBuild.startedAt;
  const doneCount = Math.min(activeBuild.databases.length, Math.floor((elapsed / activeBuild.durationMillis) * activeBuild.databases.length));
  for (const database of activeBuild.databases.slice(0, doneCount)) {
    if (activeBuild.pending.includes(database)) indexedAtByDatabase.set(database, new Date().toISOString());
  }
  activeBuild.pending = activeBuild.databases.slice(doneCount);
  if (activeBuild.pending.length === 0) activeBuild = null;
}

function startIndexBuild(trigger, databases) {
  if (databases.length === 0) return;
  activeBuild = { startedAt: Date.now(), durationMillis: BUILD_MILLIS * Math.max(0.1, databases.length / 200), databases, pending: [...databases] };
  indexLog.builds.push({ trigger, databases: [...databases] });
}

// ---------- search ----------

function rank(entries, query) {
  const dotIndex = query.indexOf(".");
  const schemaNeedle = dotIndex >= 0 ? query.slice(0, dotIndex).toLowerCase() : "";
  const nameNeedle = (dotIndex >= 0 ? query.slice(dotIndex + 1) : query).toLowerCase();
  const scored = [];
  for (const entry of entries) {
    const lowerName = entry.name.toLowerCase();
    const position = lowerName.indexOf(nameNeedle);
    if (position < 0) continue;
    if (schemaNeedle && !entry.schema.toLowerCase().includes(schemaNeedle)) continue;
    scored.push({ entry, score: lowerName === nameNeedle ? 0 : position === 0 ? 1 : 2 });
  }
  scored.sort((left, right) => left.score - right.score || left.entry.name.length - right.entry.name.length
    || (left.entry.schema < right.entry.schema ? -1 : left.entry.schema > right.entry.schema ? 1 : 0)
    || (left.entry.name < right.entry.name ? -1 : left.entry.name > right.entry.name ? 1 : 0));
  return scored;
}

// ---------- describe / definition ----------

function describePostgres(kind, schema, name) {
  const isTableLike = ["table", "partitioned_table", "partition", "foreign_table"].includes(kind);
  return {
    kind, schema, name, comment: name === "users" ? "Application users" : undefined,
    columns: [
      { name: "id", type: "bigint", nullable: false, default: "nextval('seq')", ordinal: 1, isPrimaryKey: true },
      { name: "name", type: "text", nullable: true, ordinal: 2, isPrimaryKey: false },
      { name: "created_at", type: "timestamp with time zone", nullable: false, default: "now()", ordinal: 3, isPrimaryKey: false },
      { name: "payload", type: "jsonb", nullable: true, ordinal: 4, isPrimaryKey: false },
    ],
    indexes: isTableLike ? [
      { name: `${name}_pkey`, definition: `CREATE UNIQUE INDEX ${name}_pkey ON ${schema}.${name} USING btree (id)`, unique: true, primary: true, backsConstraint: true },
      { name: `${name}_name_idx`, definition: `CREATE INDEX ${name}_name_idx ON ${schema}.${name} USING btree (name)`, unique: false, primary: false, backsConstraint: false },
    ] : [],
    constraints: isTableLike ? [
      { name: `${name}_pkey`, type: "primary_key", definition: "PRIMARY KEY (id)", validated: true },
      { name: `${name}_name_check`, type: "check", definition: "CHECK (name <> '')", validated: true },
    ] : [],
    triggers: isTableLike && name === "users" ? [{ name: "users_updated", definition: "BEFORE UPDATE ON users EXECUTE FUNCTION set_updated_at()", enabled: true }] : [],
    foreignKeys: [],
  };
}

function describeClickHouse(kind, database, name) {
  return {
    kind, schema: database, name,
    columns: [
      { name: "id", type: "UInt64", nullable: false, ordinal: 1, isPrimaryKey: true, isSortingKey: true },
      { name: "ts", type: "DateTime", nullable: false, ordinal: 2, isPrimaryKey: false, isPartitionKey: true },
      { name: "payload", type: "String", nullable: false, ordinal: 3, isPrimaryKey: false },
    ],
    indexes: [], constraints: [], triggers: [], foreignKeys: [],
    engine: kind === "table" ? { engine: "MergeTree", partitionKey: "toYYYYMM(ts)", sortingKey: "id", primaryKey: "id", ttl: "ts + INTERVAL 90 DAY", totalRows: 123456, totalBytes: 9876543 } : undefined,
  };
}

// ---------- routing ----------

/** `POST /estimate`: a statement naming a "huge" table reads 3.2 billion rows. */
export function estimateFor(sql) {
  return { tables: [{ database: "default", table: "huge", rows: /huge/.test(sql) ? 3_200_000_000 : 8192 }] };
}

/** Returns true when the request was an explorer request (and has been answered). */
export async function handleExplorerRequest(request, response, url, body, profiles, sendJson) {
  const match = /^\/api\/profiles\/([^/]+)\/(databases|schemas|objects|search|object|definition|refresh|index\/refresh)$/.exec(url.pathname);
  if (!match) return false;
  const profile = profiles.find((candidate) => candidate.id === decodeURIComponent(match[1]));
  const endpoint = match[2];
  explorerLog.push({ method: request.method, endpoint, profileId: match[1], query: Object.fromEntries(url.searchParams), at: Date.now() });
  if (!profile) return sendJson(response, 404, { message: "unknown profile" }) || true;
  const isClickHouse = profile.kind === "clickhouse";
  if (profile.kind === "redis") return sendJson(response, 400, { message: "this profile has no explorer" }) || true;
  const param = (name) => url.searchParams.get(name) ?? "";

  if (endpoint === "index/refresh" && request.method === "POST") {
    refreshCounts.indexRefresh += 1;
    if (isClickHouse) {
      const requested = requestedDatabases(url);
      if (requested.length === 0) return sendJson(response, 400, { message: "databases or allDatabases is required" }) || true;
      advanceBuild();
      startIndexBuild("refresh", requested);
    }
    cachedAtByKey.clear();
    cachedFloor = new Date().toISOString();
    response.writeHead(202, { "Content-Type": "application/json" });
    response.end(JSON.stringify({ started: isClickHouse }));
    return true;
  }
  if (endpoint === "refresh" && request.method === "POST") {
    refreshCounts.refresh += 1;
    refreshCounts.refreshCalls.push({ profileId: profile.id, database: param("database"), schema: param("schema") });
    touchCachedAt(`${profile.id}|${param("database")}|${param("schema")}`);
    sendJson(response, 200, { cachedAt: new Date().toISOString() });
    return true;
  }

  if (endpoint === "databases") {
    const names = isClickHouse ? CLICKHOUSE_DATABASES : postgresDatabases(profile);
    const defaultName = profile.database;
    sendJson(response, 200, { databases: names.map((name) => ({ name, isDefault: name === defaultName })), cachedAt: cachedAtFor(`${profile.id}||`) });
    return true;
  }

  if (endpoint === "schemas") {
    const database = param("database") || profile.database;
    if (isClickHouse) {
      sendJson(response, 200, { schemas: CLICKHOUSE_DATABASES.map((name) => ({ name })), cachedAt: cachedFloor });
      return true;
    }
    if (database === "warehouse" && !flakyUsed.has(profile.id)) {
      flakyUsed.add(profile.id);
      sendJson(response, 502, { message: "connection to warehouse refused (mock, first attempt)" });
      return true;
    }
    sendJson(response, 200, {
      schemas: POSTGRES_SCHEMAS.map((name) => ({ name, comment: name === "audit" ? "Audit trail" : undefined, counts: schemaCounts(database, name) })),
      cachedAt: cachedAtFor(`${profile.id}|${database}|`),
    });
    return true;
  }

  if (endpoint === "objects") {
    const database = param("database") || profile.database;
    const limit = Math.min(Number(param("limit")) || 5000, 20000);
    if (isClickHouse) {
      if (!param("database")) return sendJson(response, 400, { message: "database is required" }) || true;
      if (!CLICKHOUSE_DATABASES.includes(database)) return sendJson(response, 404, { message: `unknown database ${database}` }) || true;
      const all = clickHouseObjects(database);
      const nodes = [{ name: database, objects: all.slice(0, limit) }, { name: "", global: true, objects: GLOBAL_FUNCTIONS }];
      sendJson(response, 200, { schemas: nodes, truncated: all.length > limit, cachedAt: cachedAtFor(`${profile.id}|${database}|`) });
      return true;
    }
    const schema = param("schema");
    if (!schema) return sendJson(response, 400, { message: "schema is required" }) || true;
    if (!POSTGRES_SCHEMAS.includes(schema)) return sendJson(response, 404, { message: `unknown schema ${schema}` }) || true;
    const all = postgresSchemaObjects(database, schema);
    sendJson(response, 200, { schemas: [{ name: schema, objects: all.slice(0, limit) }], truncated: all.length > limit, cachedAt: cachedAtFor(`${profile.id}|${database}|${schema}`) });
    return true;
  }

  if (endpoint === "search") {
    const query = param("q");
    if (!query) return sendJson(response, 400, { message: "q is required" }) || true;
    await sleep(query.includes("slow") ? 800 : 30);
    const limit = Math.min(Number(param("limit")) || 200, 1000);
    if (isClickHouse) {
      let requested = requestedDatabases(url);
      if (requested.length === 0 && param("database")) requested = [param("database")];
      if (requested.length === 0) return sendJson(response, 400, { message: "databases or allDatabases is required" }) || true;
      advanceBuild();
      const missing = requested.filter((database) => !indexedAtByDatabase.has(database));
      const savedOnly = param("savedOnly") === "1";
      if (missing.length > 0 && !activeBuild && !savedOnly) {
        startIndexBuild("search", missing);
        advanceBuild();
      }
      indexLog.searches.push({ query, databases: [...requested] });
      const databaseFilter = param("database");
      const requestedSet = new Set(requested);
      const candidates = buildClickHouseIndex().filter((entry) => (
        (entry.database === "" || (requestedSet.has(entry.database) && indexedAtByDatabase.has(entry.database)))
        && (databaseFilter ? entry.database === databaseFilter : true)
      )).map((entry) => ({ ...entry, schema: entry.database }));
      const scored = rank(candidates, query);
      const done = requested.filter((database) => indexedAtByDatabase.has(database) && !(activeBuild?.pending.includes(database))).length + 1;
      const building = activeBuild !== null && requested.some((database) => !indexedAtByDatabase.has(database) || activeBuild.pending.includes(database));
      const indexedTimes = requested.map((database) => indexedAtByDatabase.get(database)).filter(Boolean).sort();
      sendJson(response, 200, {
        results: scored.slice(0, limit).map(({ entry }) => ({ database: entry.database, schema: entry.schema, kind: entry.kind, name: entry.name })),
        truncated: scored.length > limit,
        missingDatabases: savedOnly ? missing.length : undefined,
        indexState: building ? "building" : indexedTimes.length === 0 ? "none" : "ready",
        indexedAt: indexedTimes[0],
        progress: building ? { databasesDone: done, databasesTotal: requested.length + 1 } : undefined,
      });
      return true;
    }
    const database = param("database") || profile.database;
    const candidates = [];
    for (const schema of POSTGRES_SCHEMAS) {
      for (const object of postgresSchemaObjects(database, schema)) candidates.push({ ...object, schema, database });
    }
    const scored = rank(candidates, query);
    sendJson(response, 200, {
      results: scored.slice(0, limit).map(({ entry }) => ({ database, schema: entry.schema, kind: entry.kind, name: entry.name, parent: entry.parent, arguments: entry.arguments })),
      truncated: scored.length > limit,
    });
    return true;
  }

  // object / definition
  const kind = param("kind");
  const name = param("name");
  const schema = param("schema") || param("database");
  if (!kind || !name) return sendJson(response, 400, { message: "kind and name are required" }) || true;
  if (["function", "procedure", "aggregate", "trigger_function", "type"].includes(kind) && endpoint === "object") {
    return sendJson(response, 422, { message: `cannot describe a ${kind}` }) || true;
  }
  if (endpoint === "object") {
    sendJson(response, 200, isClickHouse ? describeClickHouse(kind, schema, name) : describePostgres(kind, schema, name));
    return true;
  }
  if (isClickHouse) {
    sendJson(response, 200, { sql: kind === "function" ? `CREATE FUNCTION ${name} AS (x) -> x + 1` : `CREATE TABLE ${schema}.${name} (id UInt64) ENGINE = MergeTree ORDER BY id`, approximate: false });
  } else if (["function", "procedure", "view", "materialized_view", "trigger_function"].includes(kind)) {
    sendJson(response, 200, { sql: `CREATE OR REPLACE ${kind === "procedure" ? "PROCEDURE" : kind === "view" ? "VIEW" : "FUNCTION"} "${schema}"."${name}"(${param("arguments")}) AS ...;`, approximate: false });
  } else {
    sendJson(response, 200, { sql: `CREATE TABLE "${schema}"."${name}" (\n  id bigint NOT NULL,\n  name text\n);`, approximate: true });
  }
  return true;
}
