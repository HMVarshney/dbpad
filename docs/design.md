# dbpad — design

A native macOS client for working with production databases. v1 is a lightweight
**ClickHouse, Postgres and Redis** client that replaces DataGrip for daily work; Kafka/AutoMQ and S3 browsers follow
as separate modules.

## Why

DataGrip uses too much memory (JVM heap plus full-schema introspection and indexing). dbpad trades DataGrip's
deep SQL intelligence (parser-based completion, refactoring, inspections) for a small footprint and
ClickHouse-aware behaviour.

**Target:** under ~200 MB resident with a few connections and tabs open (to be measured, not promised).

## Non-goals

- Context-aware completion that resolves aliases, CTEs and subqueries (needs a full parser per dialect).
- Refactoring, inspections and static analysis.
- Schema diff, ER diagrams, VCS integration.
- Any database other than ClickHouse and Postgres.

## Stack

| Layer | Choice | Why |
| --- | --- | --- |
| Backend | Go | `pgx` and `clickhouse-go` v2 handle dynamic result sets (unknown columns) cleanly; Rust drivers need per-type mapping or typed rows. |
| Shell | Wails v2 | Uses the system WKWebView on macOS: no bundled Chromium, small binary, low idle memory. |
| Editor | CodeMirror 6 + `@codemirror/lang-sql` | A real editor for free: highlighting, schema completion, multi-cursor, search. |
| Grid | TanStack Table + TanStack Virtual | Virtualized rows and columns; required for 100k+ row results. |
| Frontend | TypeScript + Svelte (or React) | Svelte has less runtime and is plenty for this. |
| Local state | SQLite (`modernc.org/sqlite`, pure Go) | Connections metadata, query history, snippets, schema cache. |
| Secrets | macOS Keychain (`github.com/zalando/go-keyring`) | Passwords never in SQLite or files. |
| Formatter | own token-based layout (`web/src/components/format`) | Matches DataGrip's formatter output for Postgres and ClickHouse (goldens). |

## Architecture

```
┌──────────────── WKWebView (TS/Svelte) ────────────────┐
│ Editor tabs (CM6) │ Result tabs (virtual grid) │ Tree │
└────────────▲───────────────────────────────▲──────────┘
             │ Wails bindings (calls)         │ events (row batches, progress)
┌────────────┴───────────────────────────────┴──────────┐
│ Go core                                                │
│  conn manager ─ Driver interface ─┬─ pg (pgx pool)     │
│                                   └─ ch (clickhouse-go)│
│  query runner (cancel, row cap, streaming)             │
│  schema service (lazy, per database, cached)           │
│  edit service (PG transactions / CH statement preview) │
│  import service │ explain service │ history/snippets   │
│  SQLite store │ Keychain                               │
└────────────────────────────────────────────────────────┘
```

**Sources are pluggable.** Each connection has a *source kind* (`postgres`, `clickhouse`, later `redis`, `kafka`).
A kind declares capabilities (`sql`, `schema`, `edit`, `explain`, `import`, `keys`, `topics`), and the UI shows only
the panels a kind supports. Connections, Keychain, tabs, history and the result grid are shared across kinds;
the SQL editor and schema tree are the `sql` and `schema` capability panels, not the core of the app.

**Modules.** Each source kind is a module in its own folder (Go package + UI panels) that depends only on the
shared core: connections, secrets, tabs, the virtual grid, the value viewer, history and safety guards.
Modules never import each other.

**Shared connection profiles.** Profiles (name, kind, host, port, database/bucket, read-only flag, prod tag; no
secrets) load from a shared config file kept in a team repo, plus a personal file for local additions.
Credentials stay per person: database passwords in the Keychain, AWS through the standard credential chain
(`~/.aws` profiles / SSO). Prod-tagged profiles default to read-only.

**SQL driver interface** (Postgres and ClickHouse): `Connect`, `Query(ctx, sql, params, rowCap) → stream`,
`Cancel(queryId)`, `ListDatabases`, `ListObjects(db)`, `Columns(db, table)`, `DDL(object)`, `Explain(sql, mode)`,
`Import(table, reader, format, mapping)`, `ApplyEdits(changeset)`.

**Results are streamed** to the UI in batches of about 1k rows over Wails events. The Go side never holds more
than the row cap.

## Features

### 1. Connections

- Postgres and ClickHouse. ClickHouse defaults to HTTP (8123/8443) so tab sessions survive query errors;
  native (9000/9440) is optional and resets the tab's session after any error (driver behaviour).
- Host, port, user, database, TLS. Password stored in the Keychain.
- **Read-only flag per connection:** Postgres sets `default_transaction_read_only = on`, ClickHouse sets `readonly = 2`
  (not 1: the row cap needs per-query settings). Statements that try to switch read-only off are blocked by the app.
  This is an **accident guard, not a security boundary**: both servers let a session override it in ways the app
  cannot fully catch (e.g. Postgres `set_config()`). Real enforcement for prod = a read-only database user.
  The grid and import are disabled on read-only connections.
- Colour tag per connection (e.g. red for prod), shown on every tab.
- Auto-disconnect after N minutes idle.
- Open question: SSH tunnels (see below).

### 2. Query editor

- Tabs, each bound to a connection and database. Tab contents autosave to SQLite.
- **Each tab is a session** with its own server connection: `BEGIN … ROLLBACK`, `SET` and temporary tables carry
  over between statements in that tab and are invisible to other tabs. Closing the tab (or switching its
  connection/database) ends the session; an open transaction is rolled back. If the connection drops, the tab
  shows "session reset" instead of silently reconnecting.
- **Row cap without breaking the session:** Postgres SELECTs run through a cursor (`DECLARE … ; FETCH cap+1`), so
  hitting the cap never cancels anything or aborts an open transaction. ClickHouse uses
  `max_result_rows` + `result_overflow_mode = break` and drains the last block.
- Run the statement under the cursor (Cmd+Enter), the selection, or all statements (each into its own result tab).
- **Cancel:** Postgres protocol cancel request (same as `pg_cancel_backend`), ClickHouse `KILL QUERY WHERE query_id = …`
  sent over a separate shared connection. Both keep the tab's session. If the server has not stopped after 5 s,
  the client drops the connection (session reset).
- **Row cap** (default 1,000, configurable per run). Streaming stops at the cap; "fetch more" re-runs with a higher cap.
- **Query parameters:** `:name` and `${name}` placeholders prompt for values before the run. The last values are
  remembered per tab. Values are bound as parameters, never spliced into the SQL string.
- **Formatter:** Cmd+Alt+L via dbpad's own DataGrip-matched layout (see `web/src/components/format/golden/README.md`).
- **Snippets / live templates:** e.g. `sel` → `SELECT * FROM |`; user-editable, stored in SQLite.
- **Completion:** keywords, functions (pulled from `system.functions` for ClickHouse, `pg_proc` for Postgres),
  databases, tables and columns, matched by name (no alias resolution).
- **Go to definition / find usages:** Cmd+click on a table or column name opens it in the schema tree;
  find usages searches open tabs and history.

**Batch runs.** A console can run hundreds of statements: one at a time (default) on the tab's session, or in
parallel (2–8 at once, at most 8 per connection) on short-lived worker sessions that are closed afterwards. Parallel
runs share no transaction, SET values or temp tables, so scripts that depend on them run one at a time. On failure
the run stops (default) or skips; it always stops when a one-at-a-time failure leaves a transaction open or resets
the session. Data-changing statements are shown and confirmed once when they run in parallel, on writable prod, or on
ClickHouse (where a single statement asks too). A run report
(statement outcomes, never result rows; kept in memory) shows progress and the result.

### 3. Results

- Virtualized grid. **Multiple result tabs** per query run.
- **Pin a result** so the next run opens a new tab; two pinned results can be compared side by side
  (cell diff on matching row index or a chosen key column).
- **Filter and sort** in the grid header are pushed down as `WHERE` / `ORDER BY` around the original query
  (`SELECT * FROM (<query>) WHERE … ORDER BY …`) and re-run.
- **Per-column filters** (funnel icon on each header, DataGrip style): a condition (`=`, `≠`, `<`, `>`, `≤`, `≥`,
  `contains`, `starts with`, `is NULL`, `is not NULL`) or ticked values from the column's top 100 values (loaded with a
  `GROUP BY` over the original query on the tab's session, no result tab replaced). The list keeps to the rows matching
  the other filters; its search box looks through the whole column on the server when there are more than 100 values. There is one filter, the WHERE
  text (DataGrip style): applying a funnel writes `<column> <op> <literal>` into the WHERE bar (replacing that column's
  earlier term, keeping everything else as typed) and re-runs; there are no separate chips. Values are written as escaped
  SQL literals by `web/src/components/sqlLiterals.ts` (decision 2026-12-20).
- **Value viewer** side panel: pretty-prints JSON, ClickHouse `Array` / `Map` / `Tuple`, Postgres `jsonb` / arrays,
  long text, binary as hex.
- **Copy / export** selected rows or the whole result as CSV, TSV, JSON, Markdown table, or SQL `INSERT`s.

### 4. Row editing

**Postgres: full editing.**
- Only for single-table results whose table has a primary key (detected from `pg_index`). Otherwise read-only, with the reason shown.
- Edit cells, add rows, delete rows. Pending changes are highlighted and can be reverted individually.
- Commit runs all changes in one transaction: `UPDATE … WHERE <pk> = $n`, `INSERT`, `DELETE`. Any failure rolls back
  everything. Each `UPDATE` / `DELETE` must affect exactly one row or the transaction aborts.
- "Preview SQL" shows the statements before committing.

**ClickHouse: generated statements only, never silent.**
- Editing produces statements shown in a preview; nothing runs until the user confirms.
- Uses lightweight `DELETE` and, where the server version supports it, lightweight `UPDATE`; otherwise
  `ALTER TABLE … UPDATE / DELETE` (a mutation), with a warning that it rewrites parts and runs asynchronously.
- Requires the user to pick the key columns that identify a row (default: the table's `ORDER BY` key).
- ReplacingMergeTree tables: offer "insert new version" instead of a mutation.

### 5. Schema browser and DDL

- Tree: connection → database / schema → tables, views, materialized views, dictionaries (ClickHouse), functions,
  sequences (Postgres). Loaded lazily per database and cached in SQLite with a manual refresh.
  **Never introspect the whole server up front.**
- The database list is filterable; hidden databases (e.g. ClickHouse `system`, `INFORMATION_SCHEMA`) are not loaded.
- **DDL view** opens as a read-only editor tab:
  - ClickHouse: `SHOW CREATE TABLE | VIEW | DICTIONARY`.
  - Postgres: rebuilt from the catalog: columns, types, defaults, identity, `pg_get_constraintdef`,
    `pg_get_indexdef`, `pg_get_triggerdef`, `pg_get_viewdef`, `pg_get_functiondef`, comments.
    Goal: matches `pg_dump --schema-only` for ordinary tables. Partitioning, grants and ownership come later.
- Table info: row count estimate, size (`system.parts` / `pg_total_relation_size`), engine, partition and sort key.

### 6. Explain view

- **Postgres:** `EXPLAIN (FORMAT JSON[, ANALYZE, BUFFERS])` rendered as a collapsible tree: node type, relation,
  estimated vs actual rows, cost, time, buffers. The most expensive nodes are highlighted.
  `ANALYZE` actually executes the query: for DML it runs inside a transaction that is always rolled back,
  with a warning.
- **ClickHouse:** tabs for `EXPLAIN indexes = 1` (shows parts and granules selected per index),
  `EXPLAIN PIPELINE`, `EXPLAIN ESTIMATE`, and `EXPLAIN SYNTAX`. Rendered as highlighted text; granules read vs total
  is surfaced at the top.

### 7. Data import from files

- Formats: CSV, TSV, JSON Lines; Parquet for ClickHouse (Parquet for Postgres later).
- Flow: choose file → preview the first 100 rows with detected delimiter, header and types → map file columns to
  table columns (auto-match by name) → confirm with the row count and target shown → stream.
- **Postgres:** `COPY … FROM STDIN` via `pgx.CopyFrom`, in one transaction; failure rolls back.
- **ClickHouse:** `INSERT INTO … FORMAT CSVWithNames | TSVWithNames | JSONEachRow | Parquet`, streamed from the file
  in blocks. Not atomic: on failure, report the rows inserted so far.
- Imports only into **existing tables** in v1. Blocked on read-only connections. Shows a strong confirmation on
  connections tagged prod.

### 8. History

- Every run is recorded: SQL, connection, database, duration, row count, error. Searchable; re-open in a tab.

### 9. Redis (v1 module)

Via `go-redis`, as its own module (no SQL editor; shares connections, Keychain, tabs, grid, value viewer, history):
- key browser using `SCAN` with a pattern and a count cap (never `KEYS`), grouped by `:` prefix as a tree;
  type, TTL and memory (`MEMORY USAGE`) per key, loaded lazily;
- type-aware viewers: string (value viewer: JSON pretty-print, hex for binary), hash and zset in the grid,
  list and stream paginated (`LRANGE`, `XRANGE`), set via `SSCAN`;
- edit value, delete key, set/clear TTL: prod-guarded and previewed as the exact command;
- command console: any command on writable profiles; on read-only profiles only an allowlist of read commands
  (`GET`, `HGETALL`, `SCAN`, `TTL`, `TYPE`, `INFO`, …), because Redis has no server-side read-only mode for a client;
- database index selection (`SELECT n`) per tab; TLS and ACL user/password; cluster mode later if needed.

## Safety rules (because there is no staging)

1. Read-only connections block all writes in the app (edits, import) and set the server's read-only mode; statements
   switching it off are blocked. This guards against accidents only — prod profiles should use read-only DB users.
2. Nothing on ClickHouse that rewrites data runs without showing the exact statement first.
3. Postgres edits are transactional and fail closed (an update hitting ≠ 1 row aborts everything).
4. Parameters are bound, never interpolated (the Go side). The one exception is the grid's WHERE text, which is user SQL:
   the funnel writes escaped literals into it (decision 2026-12-20).
5. Secrets only in the Keychain; never logged. History stores SQL text, not parameter values marked secret.

## Milestones

| # | Scope | Estimate |
| --- | --- | --- |
| M1 | Wails skeleton, connections + Keychain, editor tabs, run/cancel, row cap, virtual grid, history | ~4–8 h (guess) |
| M2 | Schema tree (lazy), completion, DDL view, table info, go to definition | ~3–6 h (guess) |
| M3 | Multiple result tabs, pin/compare, filter/sort pushdown, value viewer, copy/export, formatter, snippets, parameters | ~3–6 h (guess) |
| M4 | Postgres row editing, ClickHouse statement preview editing | ~2–4 h (guess) |
| M5 | Explain view (both engines) | ~1–2 h (guess) |
| M6 | File import | ~2–4 h (guess) |
| M7 | Redis module | ~3–6 h (guess) |
| | **Total (AI work)** | **~18–36 h (sum)** |

About 6–10 of your stops in total to test each milestone. The biggest risk is grid performance with wide
ClickHouse results; M1 includes a test with 100k rows × 50 columns.

## Later: more sources (vision, not scheduled)

Start these only after M1–M7 are in daily use. None of them reuses the SQL editor; they reuse connections,
the Keychain, tabs, the virtual grid, the value viewer and history.

- **Kafka and AutoMQ** (AutoMQ speaks the Kafka protocol, so one source kind covers both), via `franz-go`:
  - topic list with partitions, replication, sizes and config;
  - consumer groups with lag per partition;
  - message browser: from offset / timestamp / latest N, partition filter, key/value search, decoded as
    JSON / string / Avro / Protobuf (schema registry later), shown in the grid with the value viewer;
  - produce a message (prod-guarded, previewed); reset consumer group offsets (prod-guarded, previewed).
- **S3**, via `aws-sdk-go-v2`. Built (2026-12-24, see `docs/decisions.md`): folder navigation, Parquet files and folders as
  table tabs, SQL over them in DuckDB (or dbpad's own experimental engine). Still open:
  - a bucket list (a connection names its bucket today);
  - preview of other files: text/JSON pretty-printed, CSV/TSV/JSON Lines head in the grid, images inline;
  - download, upload, copy presigned URL;
  - delete and overwrite (prod-guarded, confirmed with the full key list).

The same safety rules apply: read-only connections block writes, and anything that changes data is previewed.

## Later: shipping to the team

Only once the v1 client is in daily use by one person, then handed to one teammate:
- signed and notarized macOS build (Apple Developer account) with auto-update; Windows/Linux only if asked;
- per-session write unlock on prod profiles and a local audit log of write statements;
- a central audit log only if someone needs it (it is a separate service).

## Open questions

1. **SSH tunnels:** needed to reach any ClickHouse or Postgres host? If yes, they go into M1 (`golang.org/x/crypto/ssh`).
2. ~~ClickHouse version~~ — answered: **25.8 is the only supported ClickHouse** (`25.8.4.13` and later). Lightweight `DELETE` is available; lightweight `UPDATE` needs
   per-table settings, so it is detected per table and falls back to `ALTER TABLE … UPDATE`. Local tests should run
   on 25.8.
3. ~~Name~~ — answered: dbpad.
