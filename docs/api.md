# dbpad local HTTP API (v1)

The Go handler (`internal/server`) serves the UI and this API to the native app's webview.

## Security

- The API is served in-process by the native app (Wails asset handler); there is no network listener.
- There is no app-level authentication. Credentials are per connection: the database user and password
  (password in the macOS Keychain).
- Every `/api/*` response carries `Cache-Control: no-store`; all responses carry `X-Content-Type-Options: nosniff`.

## Types (JSON)

```ts
type Kind = "postgres" | "clickhouse" | "redis";

interface Profile {
  id: string; name: string; kind: Kind; host: string; port: number; database: string; user: string;
  tls: boolean; protocol?: "http" | "native"; readOnly: boolean; prod: boolean; color?: string;
  origin: "shared" | "personal"; hasPassword: boolean;
  readOnlyUser?: string; hasReadOnlyPassword: boolean;   // the user AI access connects as (S3: a read-only access key ID)
  aiAccess: boolean;
}

// Profile fields minus id, origin, hasPassword. readOnly omitted = defaults to prod. port 0 = default for the kind.
interface ProfileInput {
  name: string; kind: "postgres" | "clickhouse"; host: string; port: number; database: string; user: string;
  tls: boolean; protocol?: "http" | "native" | ""; readOnly?: boolean; prod: boolean; color?: string;
}
type TestResult =
  | { ok: true; serverVersion: string; latencyMs: number; warning?: string }  // warning: ClickHouse version is not 25.8
  | { ok: false; message: string };

interface Column {
  name: string; type: string;
  // Postgres only; omitted for computed columns. Identify the source table column (pg_class OID, pg_attribute attnum).
  sourceTableOid?: number; sourceColumnNumber?: number;
}

interface EditTarget {
  editable: boolean; reason?: string;            // reason is set when not editable
  schema?: string; table?: string; tableOid?: number;
  keyColumns?: string[];                         // primary key, in key order
  columnNames?: Record<number, string>;          // result column index -> table column name
}
interface RowChange {
  kind: "update" | "insert" | "delete";
  key?: Record<string, unknown>;                 // PK column -> original value (update, delete): exactly the PK columns
  values?: Record<string, unknown>;              // column -> new value (update needs >= 1, insert)
}
interface EditResult { applied: number; inUserTransaction: boolean }

interface QuerySummary {
  hasResultSet: boolean; rowsReturned: number; rowsAffected: number; truncated: boolean;
  durationMs: number;
}

interface Statement { text: string; start: number; end: number }   // JS string indexes (UTF-16), end exclusive
interface HistoryEntry {
  id: number; profileId: string; database: string; statement: string; startedAt: string; // RFC 3339
  durationMs: number; rowsReturned: number; rowsAffected: number; errorMessage: string;
  origin?: "ai";   // run by an AI tool (dbpad-mcp)
}
```

Cell values are JSON: `null`, booleans, numbers (only when exactly representable), strings (big ints, decimals,
timestamps, UUIDs, hex `\x…` for binary), arrays and objects (JSON, ClickHouse Array/Map/Tuple, Postgres arrays).

## Endpoints

| Method + path | Body | Response |
| --- | --- | --- |
| `GET /api/profiles` | — | `{ profiles: Profile[] }` |
| `POST /api/profiles` | `ProfileInput & { password?: string }` | `201 Profile`. Id is generated (`<name-slug>-<4 hex>`), immutable. Non-empty password goes to the Keychain. `400 {message}` on validation (name required and unique case-insensitively across shared + personal; kind; host; port 0–65535; protocol) |
| `PUT /api/profiles/{id}` | `ProfileInput & { password?: string }` | `200 Profile`. `password` omitted = keep stored, `""` = delete, other = replace. Closes the profile's open sessions (open transactions roll back). `403` for shared profiles (read-only in the app), `404`, `400` |
| `DELETE /api/profiles/{id}` | — | `204`. Closes its sessions and deletes the Keychain password. `403` shared, `404` |
| `POST /api/profiles/test` | `ProfileInput & { id?: string, password?: string, asReadOnlyUser?: boolean }` | `200 TestResult` (connection failures are `ok:false`, not an HTTP error; `400` only for invalid settings). Opens, pings, closes; 10 s timeout. With `id` and no `password`, the stored Keychain password is used. `asReadOnlyUser` logs in as `readOnlyUser` instead (`password` is then that user's) and adds `readOnlyCheck`, the answer of `ai-access/check`, except on S3. Nothing is saved |
| `GET /api/profiles/{id}/password` | — | `200 { password }` (`""` when none, `Cache-Control: no-store`). Only for an explicit "show" or "copy URL with password" |
| `PUT /api/profiles/{id}/read-only-password` | `{ password: string }` | `204`; the password of `readOnlyUser` (Keychain; empty string deletes). Shared profiles too |
| `PUT /api/profiles/{id}/ai-access` | `{ enabled: boolean }` | `204`; this person's own setting (`settings.yaml`), shared profiles too. `400` for kinds other than Postgres and ClickHouse, and for a prod profile without `readOnlyUser` |
| `POST /api/profiles/{id}/ai-access/check` | — | `{ checked, canChange: string[], message? }`: logs in as the saved read-only user and asks the server for its rights, without writing anything (Redis: write commands with an invalid argument, which it refuses before changing anything). `canChange` names what it may change (Postgres: in every database it can open, 50 at most). A `message` = not everything could be checked; `checked: false` without one = no read-only user, or S3, where only a real write could tell |
| `GET /api/ai-access` | — | `{ command: string, arguments: string[] }`: path of `dbpad-mcp` (`""` when it is not next to the app) and the flags that make it read the files this app was started with |
| `GET /api/chat` | — | `{ providers: [{ id, name, hasKey, usesKey }], provider, model }`; `usesKey` is false for `claude-code`, whose `hasKey` says that it is turned on; `provider` and `model` are for a first chat; a key is never returned |
| `PUT /api/chat/key` | `{ provider, key }` (`anthropic` or `openai`) | `204`; checked with the provider, then saved in the Keychain; empty string deletes. `400` when the provider does not accept it |
| `PUT /api/chat/claude-code` | `{ enabled, programPath?: string }` | `204`; `programPath` is where Claude Code is, `""` = dbpad looks for it, omitted = as saved; turning it on checks that Claude Code is installed and signed in, else `400` |
| `POST /api/chat/messages` | `{ conversationId, text, provider, model, profileId, database, mentions }` (`mentions: [{ text, tables: [{ profileId, database, schema, name }], more }]` are the tables named with `#`; those of connections without AI access are dropped; `conversationId` empty = new chat; `provider` and `model` belong together and apply from this question on; `profileId` and `database` = what is open, a hint) | NDJSON: `started`, `text`, `tool`, `toolResult`, then `done` or `error` (`aichat.Event`). After `error` the turn is not part of the chat. `404` unknown chat, `409` still answering |
| `POST /api/chat/stop` | `{ conversationId }` | `204`; the stream ends with `error` and `stopped: true` |
| `GET /api/chat/models` | — | `{ providers: [{ id, name, models: [{ id, displayName }], error }] }`, for each provider with a key (and Claude Code when on, with its model aliases), newest model first; `error` when a list can't be read |
| `GET /api/chats` | — | `{ chats: [{ id, title, provider, model, updatedAt, running }] }`, last used first |
| `GET /api/chats/{id}` | — | `{ chat, turns: [{ text, events }] }`; `events` are the lines of the stream without `started` |
| `PATCH /api/chats/{id}` | `{ title?, provider?, model? }` (the last two together) | `204` |
| `DELETE /api/chats/{id}` | — | `204`; stops the chat if it is answering |
| `POST /api/clipboard` | `{ text }` | `204`; copies natively (the web view refuses a copy after a Keychain prompt). `503` without a window |
| `PUT /api/profiles/{id}/password` | `{ password: string }` | `204` (stored in the Keychain; empty string deletes) |
| `POST /api/statements` | `{ sql: string, kind: Kind, offset?: number }` | `{ statements: Statement[], current?: Statement }` (`current` = statement at `offset`) |
| `POST /api/query` | `RunRequest` | **NDJSON stream** (see below) |
| `POST /api/query/cancel` | `{ queryId: string }` | `204` |
| `POST /api/session/close` | `{ sessionId: string }` | `204` (rolls back an open transaction) |
| `POST /api/edit/describe` | `EditRequest` (`columns` required) | `EditTarget`. Non-Postgres: `{editable:false, reason:"editing is supported for Postgres only"}`; read-only profile: `{editable:false, reason:"read-only profile"}` |
| `POST /api/edit/preview` | `EditRequest` | `{ statements: string[] }` (values as literals, display only) |
| `POST /api/edit/apply` | `EditRequest` | `EditResult`; `400` invalid change, `403` read-only, `409` tab busy or table changed, `422 {message}` a change failed (all rolled back) |
| `GET /api/history?profileId=&q=&limit=` | — | `{ entries: HistoryEntry[] }` |

```ts
interface RunRequest {
  sessionId: string;   // one per editor tab (uuid generated by the UI)
  queryId: string;     // one per run (uuid generated by the UI)
  profileId: string;
  database?: string;   // empty = profile default
  sql: string;         // ONE statement
  rowCap?: number;     // default 1000
  params?: Record<string, string>;
}
```

The UI's per-column grid filters send no `params`: they write escaped literals into the result's WHERE text (one filter,
DataGrip style). The "top values" query (`SELECT <col> AS value, count(*) AS rows FROM (<original, wrapped with the other filters and the typed search>)
AS dbpad_values GROUP BY 1 ORDER BY 2 DESC LIMIT 100`) is a normal `POST /api/query` on the tab's session.

### Editing (Postgres only)

```ts
interface EditRequest {
  sessionId: string; profileId: string; database?: string;  // the tab whose query produced the result
  columns: Column[];        // from the query's `columns` event; the server recomputes the target from these
  target?: EditTarget;      // preview/apply: as returned by describe; only its tableOid is checked (409 if it differs)
  changes?: RowChange[];    // preview/apply
}
```

- Runs on the tab's own session (409 while a statement runs there). All changes run in one transaction; every
  UPDATE and DELETE must affect exactly one row, otherwise everything is rolled back and `422` names the change.
- If the tab has an open transaction, the edits run inside it under `SAVEPOINT dbpad_edit` (a failed batch rolls back to
  the savepoint only) and `inUserTransaction` is `true`: the user still has to COMMIT. A transaction in a failed
  state refuses edits (`422`).
- Values are bound as text parameters cast to the column type (`($1::text)::jsonb`); identifiers are quoted. JSON
  strings are sent as-is, numbers and booleans as text, objects and arrays as JSON text, `null` as NULL.
- Editable only for results whose table columns all come from one plain table with a primary key present in the result.
- A successful or rolled-back batch is recorded in history as one entry (statements joined by `;\n`).

### `POST /api/query` stream

`Content-Type: application/x-ndjson`, one JSON object per line, flushed as produced:

```
{"type":"columns","columns":[{"name":"id","type":"int4","sourceTableOid":16384,"sourceColumnNumber":1}, ...]}
{"type":"rows","rows":[[1,"a"],[2,"b"], ...]}          // repeated, ~500 rows per line
{"type":"done","summary":{"hasResultSet":true,"rowsReturned":3,"rowsAffected":0,"truncated":false,"durationMs":4,"inTransaction":false}}
```

or, on failure (may come after some rows):

```
{"type":"error","message":"...","cancelled":false,"sessionReset":false,"readOnlyBlocked":false,"inTransaction":true}
```

- `cancelled`: the user cancelled it. `sessionReset`: the tab's session was lost (open transaction rolled back,
  SET values and temp tables gone); show this prominently. `readOnlyBlocked`: blocked by the read-only guard.
- `inTransaction` (on `done.summary` and on `error`): the tab's session is inside an open transaction after the statement
  (Postgres: libpq status `T` or `E`, so a failed statement inside `BEGIN` reports `true`; ClickHouse: always `false`).
  The UI keeps the last value per tab, shows a "TX" badge, and warns when closing such a tab.
- Statements that return no result set send only `done` (`hasResultSet: false`, `rowsAffected` set for Postgres).
- `409` (not a stream) with `{ "message": ... }` when the tab already has a running statement.

Errors outside the stream: non-2xx with `{ "message": string }`.

## Object explorer (Postgres + ClickHouse)

Endpoints live under `/api/profiles/{id}/…`. They never run on an editor tab's session: each call uses its own
short-lived (Postgres) or pooled (ClickHouse) connection, read-only (`default_transaction_read_only=on` /
`readonly=2`), with a ~15 s statement timeout. Aborting the request cancels the query. All names are returned **raw**
(unquoted); quoting is the UI's job.

### Refresh policy: manual only

**Nothing refreshes automatically, ever** — no interval, no refresh on app start, no refresh on expand.

- Listings (`databases`, `schemas`, `objects`) are cached in the local SQLite store and served from it. The server is
  queried only on a **cache miss** (first time a node is expanded) or an explicit **refresh**. Every listing response
  carries `cachedAt` (when the data was read from the server); the UI should show it. After an app restart the saved
  listings are served as they are, even offline.
- The ClickHouse **name index** (search) is **scoped to the databases the user selected** for the connection
  (`databases=a,b,c` or `allDatabases=1`, see below). A search builds, in the background, only the requested
  databases that have no saved slice; ticking a new database indexes just that one on the next search (the UI re-runs
  an active search when the selection changes, so that happens right then). Saved slices are never re-read
  automatically, including after a restart (`indexedAt`, the oldest requested slice, shows its age) until a refresh of
  those databases is requested. Slices of databases that are not requested stay on disk, unused: nothing deletes or
  fetches them, and they are not searched. Nothing builds at app start or on profile update.
- `describe` (`/object`) and `/definition` always read the server live (never cached, never polled).
- Refresh calls: `POST /refresh?database=X[&schema=S]` (one database or schema listing, plus that database's slice of
  the index on ClickHouse) and `POST /index/refresh?databases=…|allDatabases=1` (rebuilds the index slices of the
  requested databases only, in the background, and discards their cached listings plus the database list). After a
  refresh the UI re-requests the nodes it shows.
- An index build interrupted before it finished (app quit, profile closed or edited mid-build) is **resumed** by the
  next search that requests the missing databases: only requested databases that have no saved slice are fetched,
  saved slices are never re-read, and `indexState` is `"building"` meanwhile. A database whose fetch failed is not
  retried by later searches (the UI polls while building); only a refresh retries it (`indexError` shows the error).
  One build runs at a time: a search that needs more databases while one runs gets `"building"` and starts the rest
  on a later poll; a refresh replaces the running build. A build that includes a database unticked meanwhile may
  finish; no new work is started for it.
- Deleting a profile, or editing one so that it points at a different server (kind, host, port, database, user, TLS or
  protocol changed), deletes its cached listings and index. Rename/color/prod/read-only edits and password changes
  keep them. Any edit closes the profile's connections and cancels a running index build (resumed on the next search).

Designed for servers with ~200,000 tables: nothing returns a whole server. Databases → schemas → objects are loaded when
a node expands. ClickHouse never runs a server-wide `system.tables` query (very slow at that size): every
`system.tables` query has `database = ?`, and search is served from an in-memory index of names (≈10 MB for 200,000
objects, searched in a few ms).

| Method + path | Query | Response |
| --- | --- | --- |
| `GET /databases` | `includeSystem?` | `{ databases: DatabaseInfo[], cachedAt }` |
| `GET /schemas` | `database?`, `includeSystem?` | `{ schemas: SchemaSummary[], cachedAt }` |
| `GET /objects` | `database`, `schema`, `includeSystem?`, `limit?` | `ObjectsResult` (has `cachedAt`) |
| `GET /search` | `q`, `database?`, `databases?` \| `allDatabases?` (ClickHouse: one of them required), `kinds?`, `limit?`, `includeSystem?`, `savedOnly?` (ClickHouse: search the saved names and never start a build; `missingDatabases` counts the databases not searched) | `SearchResult` |
| `GET /object` | `database?`, `schema`, `name`, `kind`, `arguments?` | `ObjectDescription` (live) |
| `POST /estimate` | body `{ database, sql }` | `{ tables: [{ database, table, rows }] }` — ClickHouse `EXPLAIN ESTIMATE` (3 s limit, nothing is run); `422` for other kinds |
| `GET /definition` | same as `/object` | `ObjectDefinition` (live) |
| `POST /refresh` | `database?`, `schema?`, `includeSystem?` | `{ cachedAt }` — re-reads one listing, see below |
| `POST /index/refresh` | `databases?` \| `allDatabases?` (ClickHouse: one of them required) | `202 { started: boolean }` (`false` for Postgres: no index) |

`databases` is a comma-separated list (`databases=a,b,c`; a repeated parameter works too; names are trimmed, empty and
repeated ones dropped; a name containing a comma cannot be sent). `allDatabases=1` means every database, including
ones created later, and is still built database by database (never a server-wide `system.tables` query). ClickHouse
without either is `400` — an empty scope never means "everything". For `/search`, `database` (one name) only narrows
within the scope (alone, it is the scope). Postgres ignores both (its search takes `database`). `/databases` is not
scoped: the picker needs the whole list (`system.databases` / `pg_database`, cheap).

`POST /refresh` (synchronous, returns when the server was read; `502` on failure, the old cache is kept):
no params → the database list (ClickHouse: and the schema list); Postgres `database` → that database's schema list and
every cached listing of it (the UI re-requests expanded schemas); Postgres `database`+`schema` → that schema's objects;
ClickHouse `database` → that database's objects and index slice. `includeSystem` selects which variant is re-read
(both variants are discarded).

Errors: `{ message }` with `400` (missing/invalid parameter, e.g. `objects` without `schema` on Postgres or without
`database` on ClickHouse; a profile without an explorer), `404` (unknown profile, schema or object), `422` (describe/
definition requested for a kind that has none, e.g. describing a function or the definition of a Postgres dictionary),
`502` (the server could not be reached or the query failed; `message` is the server error).

```ts
type ObjectKind =
  | "table" | "partitioned_table" | "partition" | "view" | "materialized_view" | "foreign_table" | "sequence"
  | "function" | "procedure" | "aggregate" | "trigger_function" | "type" | "dictionary";

interface DatabaseInfo { name: string; isDefault: boolean }   // isDefault = the profile's database

// Postgres: one entry per schema; counts per kind (only kinds present). ClickHouse: one entry per database, no counts.
interface SchemaSummary { name: string; comment?: string; counts?: Partial<Record<ObjectKind, number>> }

interface SchemaObject {
  kind: ObjectKind; name: string; comment?: string; owner?: string;
  estimatedRows?: number;            // Postgres tables/matviews/foreign tables: pg_class.reltuples (omitted if never analyzed)
  totalBytes?: number;               // reserved; listings never contain storage statistics (describe does)
  engine?: string;                   // ClickHouse
  parent?: string; parentSchema?: string;   // partitions: the partitioned table (UI hides children when `parent` is set)
  arguments?: string;                // routines: identity argument list, e.g. "a integer, b text" or "IN a integer" (procedures)
  returns?: string;                  // routines: return type (functions)
}

interface SchemaNode {
  name: string; comment?: string;
  global?: true;                     // ClickHouse user-defined functions: name is "" and they belong to no database
  objects: SchemaObject[];           // ordered by kind (tables first), then name
}

interface ObjectsResult { schemas: SchemaNode[]; truncated: boolean; cachedAt: string /* RFC 3339 */ }

interface SearchHit { database: string; schema: string; kind: ObjectKind; name: string; parent?: string; arguments?: string }
interface SearchResult {
  results: SearchHit[]; truncated: boolean;
  // ClickHouse only (name index); absent for Postgres:
  indexState?: "ready" | "building" | "none";   // building = results come from a partial index
  indexedAt?: string;                           // oldest slice's read time (RFC 3339); absent when nothing indexed
  progress?: { databasesDone: number; databasesTotal: number };   // while building
  indexError?: string;                          // first error of the last build (some databases may be missing)
}

interface ObjectDescription {
  kind: ObjectKind; schema: string; name: string; comment?: string;
  columns: {
    name: string; type: string; nullable: boolean; default?: string; defaultKind?: string; comment?: string;
    ordinal: number; isPrimaryKey: boolean;
    generated?: "stored" | "virtual"; identity?: "always" | "by_default";      // Postgres
    isSortingKey?: boolean; isPartitionKey?: boolean;                          // ClickHouse
  }[];
  indexes: { name: string; definition: string; unique: boolean; primary: boolean; backsConstraint: boolean }[];
  constraints: { name: string; type: "primary_key" | "foreign_key" | "unique" | "check" | "exclusion"; definition: string; validated: boolean }[];
  triggers: { name: string; definition: string; enabled: boolean }[];
  foreignKeys: { name: string; columns: string[]; referencedSchema: string; referencedTable: string;
                 referencedColumns: string[]; onUpdate: string; onDelete: string }[];   // "NO ACTION" | "RESTRICT" | "CASCADE" | "SET NULL" | "SET DEFAULT"
  engine?: {                         // ClickHouse only
    engine: string; partitionKey?: string; sortingKey?: string; primaryKey?: string; samplingKey?: string;
    ttl?: string; totalRows?: number; totalBytes?: number;                  // totals are read for this one table only
  };
}

interface ObjectDefinition { sql: string; approximate: boolean }
```

### Parameters

- **`database`**: Postgres — which database to connect to (empty = the profile's default); one connection serves one
  database, so objects of database X need a connection to X. ClickHouse — a filter (one connection reads every
  database); required for `objects`.
- **`includeSystem`** `0|1|true`: also show `pg_catalog`, `information_schema`, `pg_toast*`, `pg_temp*` and extension-owned
  objects (Postgres), or the `system`/`INFORMATION_SCHEMA`/`information_schema` databases and `.inner*` tables (ClickHouse).
  Default off.
- **`/objects`**: Postgres requires `schema` (a schema is loaded when expanded; use `/schemas` for the list and counts).
  ClickHouse requires `database` (`schema` is ignored) and returns that database's node, plus (when any exist) a
  `global` node `{ name: "", global: true }` with the user-defined functions. `limit` defaults to 5000 (max 200000; above 20000 only for the tree's "Load all");
  `truncated: true` when more existed. Tables, views, materialized views and dictionaries (by engine) are in the same
  list; ClickHouse objects carry `engine` and `comment` only (no rows/bytes: those force per-table work).
- **`/search`**: `q` required. Case-insensitive substring match on the object name; when `q` contains a dot,
  the part before the first dot also has to be a substring of the schema (Postgres) or database (ClickHouse) name.
  `%` and `_` in `q` are literal. `kinds` is a comma list (`table,view`). `limit` defaults to 200 (max 1000);
  `truncated: true` when cut. Ranking: exact name match, then prefix, then substring, then shorter names, then
  schema, then name.
  - **Postgres** queries the catalog directly (`pg_class`/`pg_proc`/`pg_type` is fast at this scale) in the given
    database only (default: the profile's) — a read, not a refresh; no `indexState`.
  - **ClickHouse** searches the in-memory name index of the requested databases only (`databases` / `allDatabases`,
    optionally narrowed by one `database`); `includeSystem` is ignored (system databases and `.inner*` tables are not
    indexed). User-defined functions and config-defined dictionaries (a global slice, read once and cheap) appear in
    searches not narrowed to a database (`database` and `schema` are `""`). `schema` equals `database` in a hit.
    While `indexState` is `"building"` the results are partial (`progress.databasesTotal` counts the requested
    databases + the global slice, e.g. "indexing 12/21"); `indexedAt` and `indexState` describe the requested
    databases only. `"none"` means none of them is indexed (a build has not produced anything, e.g. it failed: see
    `indexError`; call `/index/refresh`).
- **`/object`, `/definition`**: `kind` and `name` required. Postgres needs `schema`; ClickHouse takes the database
  from `schema` (or `database`). Routines also need `arguments`, exactly as returned by `/objects` (the identity
  argument list). `/object` supports table, partitioned_table, partition, view, materialized_view, foreign_table,
  sequence (Postgres) and table, view, materialized_view, dictionary (ClickHouse); other kinds give `422`.

### Foreign keys (Postgres only)

`GET /api/profiles/{id}/foreign-keys?database=X&tableOid=N` — both directions of one table's foreign keys, read from
`pg_constraint` (`contype 'f'`, `conkey`/`confkey` in key order) on the explorer's read-only connection (never a tab
session). `tableOid` is the `sourceTableOid` of a result column. ClickHouse profiles get `422`; a missing or non-numeric
`tableOid` is `400`; a table that does not exist simply has no keys.

```json
{
  "outgoing": [{ "constraintName": "c", "columns": [{ "name": "country", "number": 3 }],
                 "target": { "schema": "s", "table": "t", "oid": 123, "columns": ["code"] } }],
  "incoming": [{ "constraintName": "c", "source": { "schema": "s", "table": "t", "oid": 456, "columns": ["parent_id"] },
                 "columns": [{ "name": "id", "number": 1 }] }]
}
```

`outgoing.columns` are this table's columns, `target.columns` the referenced ones (same order); `incoming.source.columns`
are the referencing table's columns, `incoming.columns` this table's referenced ones. Self references appear in both
lists; targets may be in other schemas. Answers are cached in server memory per (profile, database, oid) for the app's
life; `POST /refresh` of that database (or `/index/refresh`, or a profile change) clears them. Nothing refreshes them on
a timer.

### Running queries (Postgres + ClickHouse)

`GET /api/profiles/{id}/activity` → `{ "entries": ActivityEntry[] }`, longest running first. Always live (never cached),
read-only, on the explorer's own connection (never a tab session); 422 for Redis. Only the connection's own database user's statements are listed (other users' sessions never are); the
explorer's own statement is left out.

- Postgres (`pg_stat_activity`, `backend_type = 'client backend'`, `usename = current_user`): active statements and sessions
  `idle in transaction` (they hold locks). `id` = backend pid, `state` is the session state, `wait` = `wait_event_type:wait_event`, `blockedBy` =
  `pg_blocking_pids`. 
- ClickHouse (`system.processes`, `user = currentUser()`, connected node only, not other replicas): `id` = query id, `state` = `running`,
  `readRows`, `memoryBytes`.
- `query` is cut to 2000 characters; `durationMs` is the statement's runtime (idle in transaction: how long the
  transaction has been open).

`POST /api/profiles/{id}/activity/cancel` `{ "id": "<entry id>" }` → `{ "ok": true }`. Stops one statement:
`pg_cancel_backend(pid)` / `KILL QUERY WHERE query_id = … ASYNC`. It never terminates a session and never changes data, so
it is allowed on read-only and prod profiles (the UI confirms first). A statement that already finished is not an error;
a malformed id is 400; a refusal by the server (not allowed to signal that role) is 502 with the server's message.
Cancelling an `idle in transaction` session does nothing (nothing is running); the UI disables it.

### Definitions

- Views: `CREATE OR REPLACE VIEW "s"."v" AS …`; materialized views: `CREATE MATERIALIZED VIEW … WITH DATA;`;
  functions/procedures/trigger functions: `pg_get_functiondef`. These are exact (`approximate: false`).
- Reconstructed from the catalog, `approximate: true`: tables/partitions/foreign tables (columns, defaults, NOT NULL,
  constraints, partition clause, then `CREATE INDEX` for indexes not owned by a constraint — no comments, ownership,
  grants, storage options), sequences, aggregates, enum/composite/domain/range types.
- ClickHouse: the server's `create_table_query` (tables, views, materialized views, dictionaries) and the user-defined
  function's `create_query` (`kind: "function"`, no schema); `approximate: false`.

### Notes for the UI

- Search while typing: abort the previous request (`AbortController`); the server cancels the query when the request
  ends.
- Postgres partitions: hide objects with `parent` set under their `parent` (they stay searchable).
- Show `cachedAt` / `indexedAt` next to the tree and give the user Refresh actions (per database/schema node, and one
  for the connection's selected databases). Never poll `/databases`, `/schemas`, `/objects` or `/search` on a timer
  (the one exception: re-ask a ClickHouse search while its `indexState` is `"building"`).
- Send the connection's selected databases with every ClickHouse `/search` and `/index/refresh`; a search sent without
  a resolvable selection (database list not loaded yet) must wait, not fall back to `allDatabases`.
- A cache miss on `/objects` for a big database (1,000+ tables) is one server query (tens to hundreds of ms); hits are
  local.

## Dump restore / export, result export, tools, dialogs

Dump restore and export run the real `psql` / `pg_restore` / `pg_dump` programs (decision in `docs/decisions.md`); result
data export is done by dbpad itself. Everything long-running is a **job** (below). Files never pass through the web
view except the grid's already serialized text: Go reads and writes the paths chosen in the native dialogs.

### `GET /api/tools`, `GET/PUT /api/settings`

`GET /api/tools` → `{ psql?, pgRestore?, pgDump?: { path, version, major }, binDir?, candidates?: [{ directory, psql?, pgRestore?, pgDump? }] }`.
A configured folder (`postgres_bin_dir` in `settings.yaml`) is used alone. Otherwise the candidate folders are
`/opt/homebrew/opt/libpq/bin`, `/opt/homebrew/opt/postgresql@*/bin`, `/opt/homebrew/bin`, `/usr/local/opt/libpq/bin`,
`/usr/local/opt/postgresql@*/bin`, `/usr/local/bin`, `/Applications/Postgres.app/Contents/Versions/*/bin` and the folders
on `PATH`; each program's `--version` is read and the folder with all three programs and the **highest version** wins
(missing ones are taken from the best folder that has them). `candidates` lists every folder found.
`GET /api/settings` → `{ postgresBinDir }`; `PUT /api/settings { postgresBinDir }` saves it (`""` clears; 400 when the
folder does not exist).

### `PUT /api/window/theme`

Body `{"theme": "light"|"dark", "mode": "system"|"light"|"dark"}`: colours the native title bar to match the page and checks the chosen mode in View > Theme. `204`; any other value is `400`.

### `POST /api/dialog/open`, `POST /api/dialog/save`

`{ title, filters?: [{ name, pattern: "*.sql;*.dump" }], directory? }` / `{ title, defaultName, filters? }` → `{ path: string | null }`
(`null` = cancelled). The handler gets a `server.FileDialogs` from `main.go` (Wails); 501 without one.

### `POST /api/dump/inspect`

`{ path }` → `{ format: "plain" | "custom" | "tar" | "directory", sizeBytes, directory }` read from the file's first bytes
(`PGDMP` = custom, `ustar` at 257 = tar, a folder with `toc.dat` = directory archive, anything else plain SQL). 400 for a
missing path.

### Jobs

- `POST /api/jobs/restore` `{ profileId, database, filePath, format?, singleTransaction, stopOnError, noOwner, noPrivileges, clean, jobs, confirmDatabase? }`
  → `202 { jobId, warnings[] }`. Postgres only (400 otherwise). **403** for a read-only profile ("turn read-only off in
  the connection settings"). **428** `{ message, confirmationRequired: true }` for a prod profile unless `confirmDatabase`
  equals the target database (checked here, not only in the UI). 422 when the needed program is missing.
  Plain dumps run `psql --no-psqlrc --quiet -v ON_ERROR_STOP=1|0 [--single-transaction] -h -p -U -d <db>` with the file piped to
  stdin by Go (progress = bytes fed / file size); a single transaction always implies stop-on-error (a warning says so).
  Custom/tar archives run `pg_restore` (stdin for byte progress when `jobs <= 1`; directory archives and `jobs > 1` read the
  path and report no total); `jobs > 1` cannot be combined with `singleTransaction`; `clean` (= `--clean --if-exists`) is
  ignored for plain dumps. Environment: the parent's, minus every `PG*` variable, plus `PGPASSWORD` (Keychain),
  `PGSSLMODE` (`prefer`, `require` with TLS), `PGAPPNAME=dbpad-restore`, `PGCONNECT_TIMEOUT=10`; the password is never in
  argv or logs. A program older than the server adds a warning.
- `POST /api/jobs/export` `{ profileId, database, schemas[], tables[{schema,name}], content: "all"|"schema"|"data", format: "plain"|"custom", noOwner, noPrivileges, inserts, clean, outputPath }`
  → `202 { jobId }`. `pg_dump` only reads, so read-only profiles may export. **422** when `pg_dump` is older than the
  server: `pg_dump <v> can't dump a Postgres <server> server. Install Postgres <server> client tools (e.g. \`brew install postgresql@<server>\`) or set the binaries folder in Settings.`
  Names are passed as quoted patterns with `--strict-names`. Output goes to `<outputPath>.dbpad-partial` and is renamed
  on success; a failed or cancelled export leaves no file.
- `POST /api/jobs/export-data` `{ sessionId, profileId, database?, sql, params?, format: csv|tsv|json|jsonl|sql|markdown, nullAsBackslashN, tableName, outputPath }`
  → `202 { jobId }`: the "All rows" export. Re-runs the result's exact SQL and params with no row cap on **the tab's own
  session** (temp tables and an open transaction are visible; the tab is busy meanwhile, 409 if it already runs something)
  and streams rows to the file. 422 unless the statement is a read (SELECT / WITH … SELECT / VALUES / TABLE, ClickHouse also
  SHOW / DESCRIBE / EXISTS; no `INTO`, no data-changing CTE). The job ID is the query ID, so `POST /api/query/cancel` also works.
- `GET /api/jobs/{id}/events` — NDJSON, ends after `done`; the first lines are a snapshot, so a late subscriber catches up. On
  Windows it comes in rounds, like `/api/query` (see "Streams in rounds"):
  `{type:"progress", bytesDone, bytesTotal, rowsDone}` (`bytesTotal` 0 = unknown), `{type:"log", lines[], errorLines}`
  (stderr lines; the server keeps the last 500, `errorLines` counts `ERROR:`/`FATAL:`/`pg_*: error:` lines),
  `{type:"done", exitCode, durationMs, errors, cancelled, rolledBack, message}`. Updates are coalesced to ~100 ms.
- `POST /api/jobs/{id}/cancel` → 204. Restore/export: SIGINT, SIGKILL after 5 s (stdin is never closed early, so a
  cancelled `--single-transaction` restore rolls back instead of committing); result export: server-side query cancel.
  All jobs are cancelled when the app quits.

### `POST /api/files/write?path=<absolute path>`

Raw body → file (streamed, **not** subject to the 10 MiB body cap), written next to the path and renamed. The UI uses it
for "Loaded rows" exports (serialized in the browser by `web/src/components/exportFormats.ts`, whose Go twin
`internal/dataexport` serves "All rows"; both are tested against `internal/dataexport/testdata`). Formats: CSV (RFC 4180,
CRLF, header row), TSV (`\t`/`\n` escaped), JSON (array of objects), JSON Lines, SQL INSERT (Postgres `"x"`/`''`, ClickHouse
`` `x` ``/`\'`; table = the table tab's table or `exported`; containers are quoted JSON text), Markdown. NULL: empty (or `\N`
with `nullAsBackslashN`) for CSV/TSV, `null` in JSON, `NULL` in SQL/Markdown; big integers arrive as strings.

## Streams in rounds

The Windows web view gets a response only once it is complete. There, `/api/query` and `/api/jobs/{id}/events` answer
with what is ready and the header `X-Dbpad-Continue: <streamId>`; `GET /api/streams/{streamId}` gives the next part, again
with the header unless it was the last. A round ends after a second without news; `202` means nothing has been decided yet, and the
real status comes with a later round. Joined together the bodies are the normal stream (a line may span rounds). Work whose next
round is not asked for within 2 minutes is stopped.

## S3 files

`s3` profiles only (other kinds `422`, unknown profile `404`, S3 and file errors `502 {message}`). `path` is relative to
the connection's folder. Listings used by SQL are cached for a minute; `refresh` drops them.

| Request | Body | Response |
| --- | --- | --- |
| `GET /api/profiles/{id}/files?path=<folder>&token=<next page>` | — | `{ entries: FileEntry[], nextToken?: string }`: one folder, a page at a time (no `token` = the first) |
| `GET /api/profiles/{id}/files/describe?path=<file or folder>` | — | `{ path, columns: ColumnDescription[], files: number, bytes: number }` of the table the path stands for |
| `GET /api/profiles/{id}/files/content?path=<file>` | — | `FileContent`: a read-only preview of one file |
| `POST /api/profiles/{id}/files/refresh` | — | `204`; forgets cached listings and file indexes |

```ts
interface FileEntry {
  name: string;
  path: string;                        // a folder's ends with "/"
  folder: boolean;
  size: number;
  archived?: boolean;                  // in Glacier: cannot be read until restored in AWS
  modifiedAt?: string;
  view?: "table" | "text" | "image";   // files only; absent = no known way (it can still be tried as text)
}

interface FileContent {
  path: string;
  kind: "text" | "image";
  text?: string;                       // kind "text" (also "" for an empty file)
  mime?: string;                       // kind "image"
  base64?: string;                     // kind "image"
  size: number;                        // stored size (compressed, if it is)
  truncated: boolean;                  // something was left out
}
```

**Tables** (`view: "table"`): Parquet (`.parquet .parq .pq`), CSV (`.csv`), TSV (`.tsv .tab`) and JSON (`.json .jsonl
.ndjson`), all but Parquet also as `.gz` / `.zst`. In SQL a table name is a file, a folder or a `*` pattern. A table has
one format: of a folder or a pattern the first present of Parquet, CSV, TSV, JSON is read and the other files are ignored.
CSV, TSV and JSON tables span at most 1000 files. The experimental engine reads Parquet only.

- CSV and TSV over 8 MiB (1 MiB when compressed) take their column types from the first rows. When a later value turns out
  not to fit (a fraction in a whole-number column, a time in a date column), the statement runs again with types taken from
  all of the data. Smaller tables are typed from all of
  their data.
- JSON is always typed from all of its data, so showing its first rows reads all of it.

**Content**: images (`.png .jpg .jpeg .gif .webp`) come whole, up to 20 MiB. Every other file is tried as text, whatever
its extension: at most the first 1 MiB is fetched; `.gz` / `.zst` are unpacked, up to 1 MiB of text. UTF-8 (a BOM is
removed), UTF-16 with a BOM, else Latin-1; a file with NUL bytes is `502 this is not a text file`.

## Saved consoles

Each console is a `.sql` file at `<dataDir>/consoles/<connection id>/<name>.sql` plus a sidecar `.consoles.json` (see `docs/decisions.md`). Ids are opaque; the client never sends paths.

```ts
interface ConsoleInfo {
  id: string; name: string;            // name = file name without ".sql": console, console_1, …
  database: string; sizeBytes: number;
  modifiedAt: string;                  // RFC 3339 (nanoseconds): the file's modification time
  lastOpenedAt: string;
}
interface ConsoleDocument extends ConsoleInfo { text: string }
```

| Method + path | Body | Response |
| --- | --- | --- |
| `GET /api/profiles/{id}/consoles` | — | `ConsoleInfo[]`, most recently modified first (a bare array). Files created outside dbpad are adopted, files removed outside are dropped. `404` unknown profile |
| `POST /api/profiles/{id}/consoles` | `{ database }` | `201 ConsoleDocument` (empty text): the next free name `console`, `console_1`, … |
| `GET /api/consoles/{consoleId}` | — | `ConsoleDocument`; sets `lastOpenedAt`. `404` |
| `PUT /api/consoles/{consoleId}` | `{ text, baseModifiedAt? }` | `200 ConsoleInfo` (use its `modifiedAt` as the next `baseModifiedAt`). With `baseModifiedAt`, if the file's modification time differs and its text differs from `text`: `409 { message, code: "modified_on_disk", text, modifiedAt }` and nothing is written ("Keep mine" = send again with `baseModifiedAt` = that `modifiedAt`). A file deleted outside is recreated |
| `PATCH /api/consoles/{consoleId}` | `{ name?, database? }` | `200 ConsoleInfo`. `400` for an invalid name (`/`, `\`, `..`, leading dot, control characters, empty, > 100 characters) or a name already used in the connection (case-insensitive); a trailing `.sql` is dropped |
| `DELETE /api/consoles/{consoleId}` | — | `204`. The file moves to `<dataDir>/consoles/.trash/` (kept 30 days; pruned at startup) |

`DELETE /api/profiles/{id}` also moves the connection's console folder to `.trash/<connection id>-<timestamp>`. Without console storage configured the endpoints answer `503`.

## Redis (single server; Redis 6/7 and Valkey)

A Redis profile uses `host`, `port` (default 6379), `user` (ACL user, optional; empty = `default`), password (Keychain,
optional), `tls`, and `database` = the default database index as text (`"0"` when empty). `ProfileInput.kind` accepts
`"redis"`. `POST /api/profiles/test` runs `PING` + `INFO server` (`serverVersion` = `redis_version`, or
`valkey_version` when present).

The Go module is `internal/source/redis`; it implements `core.KeyValueSource`. One go-redis client (pool) per
profile + database index, opened through `Manager.Source(profileId, "<index>")`, so the database is never switched
with `SELECT` on a shared connection. No per-tab sessions. Every call has a 15 s timeout.
Nothing here refreshes by itself: each request is one user action (expand, Load more, Refresh, open a key, run).

### Types

```ts
type RedisType = "string" | "hash" | "list" | "set" | "zset" | "stream" | "none" | string; // other module types pass through (e.g. "ReJSON-RL")

interface RedisDatabase { index: number; keys: number; expires: number }       // from INFO keyspace
interface RedisKeyInfo { key: string; type: RedisType; ttlMs: number }          // ttlMs: -1 = no expiry, -2 = gone
interface RedisKeyPage { keys: RedisKeyInfo[]; cursor: string; done: boolean }   // cursor "0" + done = scan finished

interface RedisKeyDetail {
  key: string; type: RedisType; ttlMs: number;
  length: number;          // STRLEN / HLEN / LLEN / SCARD / ZCARD / XLEN; 0 for other types
  memoryBytes?: number;    // MEMORY USAGE; omitted when the command is not allowed
  encoding?: string;       // OBJECT ENCODING; omitted when not allowed
}

// One page of a key's content, as grid columns + rows (CellValue = string | number | null, like query rows).
interface RedisValuePage {
  type: RedisType;
  columns: { name: string; type: string }[];
  //   string: [value]            hash: [field, value]        list: [index, value]
  //   set:    [member]           zset: [member, score]        stream: [id, <field names of the page, in first-seen order>]
  rows: CellValue[][];
  next?: string;           // pass back as `cursor` for the next page; absent = no more
  truncated?: boolean;     // string only: value longer than 1 MiB, first 1 MiB returned
}

type RedisEdit =
  | { op: "set"; value: string }                                   // string: SET key value KEEPTTL
  | { op: "hset"; field: string; value: string } | { op: "hdel"; field: string }
  | { op: "lset"; index: number; value: string } | { op: "rpush"; value: string }
  | { op: "sadd"; member: string } | { op: "srem"; member: string }
  | { op: "zadd"; member: string; score: number } | { op: "zrem"; member: string }
  | { op: "xdel"; id: string }
  | { op: "expire"; ttlMs: number } | { op: "persist" }             // ttlMs > 0: PEXPIRE
  | { op: "unlink" };                                              // delete the key (non-blocking)

// A reply of the console, converted from RESP: nil -> null, integers -> number (string if beyond 2^53),
// bulk/simple strings -> string (invalid UTF-8 as "\x…" hex, like query values), arrays/sets -> array,
// maps -> { map: [[k, v], ...] }, errors -> { error: string }.
type RedisReply = null | number | string | RedisReply[] | { map: [RedisReply, RedisReply][] } | { error: string };
```

### Endpoints

All take `profileId` in the path and `db` (database index) as a query parameter or body field.

- `GET /api/profiles/{id}/redis/databases` → `{ databases: RedisDatabase[], count: number }`.
  `count` = `CONFIG GET databases`, falling back to 16 when CONFIG is not allowed (e.g. ElastiCache). Databases
  without keys are not in `databases`.
- `GET /api/profiles/{id}/redis/keys?db=0&match=user:*&cursor=0&count=1000` → `RedisKeyPage`.
  `SCAN cursor MATCH match COUNT 1000` repeated until at least `count` keys (max 5,000) or 50 SCAN calls or the scan ends;
  then `TYPE` and `PTTL` for the page in one pipeline. `match` defaults to `*`. Never `KEYS`.
- `GET /api/profiles/{id}/redis/key?db=0&key=<key>` → `RedisKeyDetail` (404 when the key does not exist).
- `POST /api/profiles/{id}/redis/value` `{ db, key, cursor?, count?, match? }` → `RedisValuePage`.
  `count` defaults to 500 (max 5,000). hash/set: `HSCAN`/`SSCAN` (`match` applies); list: `LRANGE` by offset;
  zset: `ZRANGE … WITHSCORES` by rank (`match` ignored); stream: `XREVRANGE` newest first from the cursor id;
  string: `STRLEN`, then `GET`, or `GETRANGE 0 1048575` when longer. Unknown types: `{ type, columns: [], rows: [] }`.
- `POST /api/profiles/{id}/redis/edit/preview` `{ db, key, keyType, edits: RedisEdit[] }` → `{ commands: string[] }`:
  the exact commands, quoted like redis-cli (`HSET "user:42" "name" "Rahul"`).
- `POST /api/profiles/{id}/redis/edit/apply` `{ db, key, keyType, edits: RedisEdit[], confirmKey? }` → `{ commands: string[] }`.
  All edits run in one `MULTI`/`EXEC`. `keyType` must match the key's current type (409 otherwise; `""` = key must not
  exist, for creating a key). **403** on a read-only profile. **428** `{ message, confirmationRequired: true }` on a prod
  profile unless `confirmKey` equals the key. Recorded in history as one entry (commands joined by `\n`).
- `POST /api/profiles/{id}/redis/command` `{ db, command: string, confirm? }` → `{ reply: RedisReply, durationMs }`.
  `command` is one command line, split like redis-cli (double/single quotes, `\"`, `\xHH`). Recorded in history.
  - **Never allowed** (400, "not supported in dbpad"): `SELECT` (use the database selector), `MULTI`, `EXEC`, `DISCARD`,
    `WATCH`, `UNWATCH`, `SUBSCRIBE`, `PSUBSCRIBE`, `SSUBSCRIBE`, `MONITOR`, `SYNC`, `PSYNC`, `QUIT`, `RESET`, `CLIENT`, `HELLO`, `AUTH`.
  - **Read-only profiles**: only the read allowlist below runs; anything else is **403** `{ message }` naming the command.
  - **Dangerous on writable profiles**: `FLUSHALL`, `FLUSHDB`, `KEYS`, `SHUTDOWN`, `DEBUG`, `CONFIG` (except `CONFIG GET`),
    `SWAPDB`, `MIGRATE`, `REPLICAOF`, `SLAVEOF`, `FAILOVER`, `SCRIPT FLUSH`, `FUNCTION FLUSH`, `FUNCTION DELETE`,
    `ACL` (except `ACL WHOAMI`/`ACL LIST`/`ACL CAT`) → **428** `{ message, confirmationRequired: true }` unless `confirm`
    equals the profile name. `KEYS` is in this list because it blocks the server on large keyspaces.
  - Read allowlist (case-insensitive): `GET GETRANGE MGET STRLEN EXISTS TYPE TTL PTTL EXPIRETIME PEXPIRETIME OBJECT
    MEMORY(USAGE|STATS) DBSIZE INFO PING ECHO TIME LASTSAVE SCAN HSCAN SSCAN ZSCAN HGET HMGET HGETALL HKEYS HVALS HLEN
    HEXISTS HSTRLEN HRANDFIELD LRANGE LINDEX LLEN LPOS SMEMBERS SISMEMBER SMISMEMBER SCARD SRANDMEMBER SINTER SUNION
    SDIFF SINTERCARD ZRANGE ZREVRANGE ZRANGEBYSCORE ZREVRANGEBYSCORE ZRANGEBYLEX ZREVRANGEBYLEX ZSCORE ZMSCORE ZRANK
    ZREVRANK ZCARD ZCOUNT ZLEXCOUNT ZRANDMEMBER XRANGE XREVRANGE XLEN XINFO XPENDING GEOPOS GEODIST GEOSEARCH GEOHASH
    PFCOUNT BITCOUNT BITPOS GETBIT RANDOMKEY SLOWLOG(GET|LEN) LATENCY(LATEST|HISTORY) CONFIG(GET) ACL(WHOAMI|CAT)
    COMMAND JSON.GET JSON.MGET JSON.TYPE JSON.STRLEN JSON.ARRLEN JSON.OBJKEYS JSON.OBJLEN`. Subcommand-restricted
    entries allow only the listed subcommands.

Errors from Redis itself come back as `200 { reply: { error } }` for `/command`, and as `422 { message }` elsewhere.

### Implementation notes (as built)

- The client speaks RESP2 (like redis-cli): `HGETALL`, `CONFIG GET`, `… WITHSCORES` replies are flat arrays; the
  console draws them as `key | value` (`returnsFlatPairs` in `web/src/state/redisReply.ts`). `{map}` only appears if
  the protocol ever changes to RESP3.
- Edit apply runs `WATCH key` + type check + `MULTI`/`EXEC`: a concurrent change is also a 409 ("changed by someone
  else while editing; reload it"). An op that does not fit `keyType`, `expire` without `ttlMs > 0` or an empty
  `edits` list is 400. Preview prints numbers bare (`LSET "k" 3 "v"`, `ZADD "k" 1.5 "m"`) and `SET "k" "v" KEEPTTL`.
- Further statuses: 502 cannot connect, 504 the 15 s timeout, 422 a Redis error outside `/command` or a non-Redis
  profile, 404 unknown profile or missing key, 400 bad `db`/`cursor`/`count`/command line.
- History: applied edits and executed commands (with `errorMessage` for Redis errors); refused ones are not recorded.
  Secrets are masked (`ACL SETUSER` passwords, `CONFIG SET *pass*`/`*auth*`, `MIGRATE … AUTH`).
- Keys with invalid UTF-8 are shown as one `\x…` hex string and cannot be opened again from that text.
- Stream pages continue with an exclusive `(id` range (Redis 6.2+). `/command` replies are not size-capped.

