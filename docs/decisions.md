# dbpad decisions

Hard-to-reverse decisions, oldest first. Append only; format and rules: the decisions skill.

## 2026-12-19 — Stack: Go + Wails + CodeMirror 6
- **Decision:** Go backend with `pgx` and `clickhouse-go` v2, Wails v2 shell on the system webview, CodeMirror 6 editor, virtualized TanStack grid, SQLite for local state, macOS Keychain for passwords.
- **Why:** Low memory is the goal. A system webview avoids bundled Chromium; Go drivers handle ad-hoc result sets with unknown columns cleanly; CodeMirror gives a real SQL editor without building one.
- **Rejected:** Rust + Tauri (weaker dynamic-result drivers, especially ClickHouse); native Go/Rust GUI toolkits (weak text editors); Electron (memory).
- **By:** AI, accepted by user
- **Replaces:** none
- **Check:** none

## 2026-12-19 — Scope: ClickHouse and Postgres only, no parser-based SQL intelligence
- **Decision:** Support only ClickHouse and Postgres. Completion is name-based; no alias/CTE resolution, refactoring or inspections. Row editing and schema DDL are in scope.
- **Why:** These are the only engines in use; parser-based intelligence is the expensive part of DataGrip and not worth rebuilding.
- **Rejected:** Full DataGrip parity.
- **By:** user
- **Replaces:** none
- **Check:** none

## 2026-12-19 — Write safety: ClickHouse writes previewed, Postgres edits transactional
- **Decision:** ClickHouse data-changing statements from the UI are always shown and confirmed before running. Postgres grid edits run in one transaction and abort if any UPDATE/DELETE affects a number of rows other than one. Read-only connections block all writes in the app and at the database.
- **Why:** There is no staging; the tool points at production data.
- **Rejected:** Silent ClickHouse mutations from grid edits; Postgres edits on tables without a primary key.
- **By:** AI, accepted by user
- **Replaces:** none
- **Check:** none yet (add tests for the edit service in M4)

## 2026-12-19 — Pluggable source kinds; Redis and Kafka/AutoMQ later
- **Decision:** v1 ships ClickHouse and Postgres only, but connections are typed by source kind with capability flags, so Redis and Kafka (covering AutoMQ) can be added later as new kinds without restructuring. SQL tooling is a capability panel, not the app's core.
- **Why:** The user wants the tool to grow into a Redis, AutoMQ and Kafka viewer; making the core source-agnostic now costs little, retrofitting it later costs a rewrite of connections and tabs.
- **Rejected:** Building Redis/Kafka support in v1 (delays the DataGrip replacement); a SQL-only core.
- **By:** user (vision), AI (pluggable-kind design), accepted by user
- **Replaces:** 2026-12-19 — Scope: ClickHouse and Postgres only, no parser-based SQL intelligence
- **Check:** none

## 2026-12-19 — Team utility: modules, shared profiles, per-person credentials
- **Decision:** The app is a data utility, not only a SQL client. Each source kind (Postgres, ClickHouse, later Redis, Kafka/AutoMQ, S3) is a separate module depending only on the shared core; modules never import each other. Connection profiles without secrets come from a shared config in a team repo plus a personal file; credentials stay per person (Keychain, AWS credential chain). Prod-tagged profiles default to read-only.
- **Why:** The user wants a tool for a whole team. Module boundaries and shared profiles are cheap now and expensive to retrofit; shared secrets would be a security regression.
- **Rejected:** Secrets in the shared config; building distribution (signing, auto-update) before the tool is in daily use.
- **By:** user (team-tool vision, S3), AI (module and profile design), accepted by user
- **Replaces:** none
- **Check:** none yet (a Go import-boundary lint between modules once code exists)

## 2026-12-19 — ClickHouse 25.8 only
- **Decision:** dbpad targets ClickHouse 25.8 only; older servers (e.g. 23.8) are not supported.
- **Why:** 25.8 is the version in use; one version keeps type handling and edit paths simple.
- **Rejected:** Supporting 23.8.
- **By:** user
- **Replaces:** none
- **Check:** none yet (connect should warn when `version()` is not 25.8)

## 2026-12-19 — Redis is in v1
- **Decision:** v1 ships Postgres, ClickHouse and Redis. Redis is its own module (key browser on SCAN, type-aware viewers, previewed writes, command console). On read-only profiles the app allows only an allowlist of read commands, since Redis cannot enforce read-only per client.
- **Why:** User decision; Redis is used daily alongside the databases.
- **Rejected:** Redis after v1.
- **By:** user (scope), AI (read-only allowlist), accepted by user
- **Replaces:** 2026-12-19 — Pluggable source kinds; Redis and Kafka/AutoMQ later
- **Check:** none yet (unit test of the read-only allowlist in M7)

## 2026-12-19 — One session per tab; ClickHouse over HTTP by default
- **Decision:** Every editor tab runs in its own server session (dedicated connection), so transactions, SET and temporary tables carry over between statements. ClickHouse profiles default to the HTTP protocol with a server-side `session_id`; native stays optional and reports a session reset after any error. Postgres row caps use a cursor (`DECLARE`/`FETCH`), never a cancel.
- **Why:** With a shared pool, `BEGIN … ROLLBACK` run statement by statement silently did nothing — unacceptable on a prod-facing tool. clickhouse-go closes a native connection after any query error, which would silently wipe a tab's session; HTTP sessions live on the server and survive that.
- **Rejected:** Shared pool per profile; native ClickHouse sessions by default; cancelling Postgres statements at the row cap (aborts open transactions).
- **By:** AI, accepted by user
- **Replaces:** none
- **Check:** `internal/source/pg` TestTransactionSpansRunsInOneTab, TestSessionSettingsSurviveTruncationAndCancel; `internal/source/ch` TestSessionKeepsSettingsAndTemporaryTables, TestSessionSurvivesQueryErrors, TestCancelStopsServerQueryAndKeepsSession

## 2026-12-19 — Read-only is an accident guard; prod needs read-only DB users
- **Decision:** The app's read-only flag sets server read-only mode (Postgres `default_transaction_read_only`, ClickHouse `readonly=2`) and blocks statements that switch it off, but it is not a security boundary. Prod profiles must use read-only database users for real enforcement.
- **Why:** Tests showed ClickHouse `readonly=2` is overridable per query (`SETTINGS readonly = 0`), and Postgres sessions can override `default_transaction_read_only`; the app's keyword guard cannot catch every route (e.g. `set_config()`).
- **Rejected:** Claiming the database enforces read-only (earlier design text); `readonly=1` (breaks the row cap).
- **By:** AI, accepted by user
- **Replaces:** 2026-12-19 — Write safety: ClickHouse writes previewed, Postgres edits transactional
- **Check:** `internal/source/pg` TestReadOnlyOverrideIsBlocked; `internal/source/ch` TestReadOnlyCannotBeOverriddenPerQuery

## 2026-12-19 — No app-level auth; the API is in-process only
- **Decision:** dbpad has no app-level authentication. The UI talks to the Go handler inside the native app's process (Wails asset handler); there is no network listener, token, or Host/Origin check. Authentication is per connection: each profile's database credentials (Keychain).
- **Why:** User decision. The browser/localhost mode that needed the token was removed; with no listener there is nothing to defend at the app level.
- **Rejected:** Keeping the loopback web-server mode and its token checks.
- **By:** user
- **Replaces:** none
- **Check:** none (if a network listener is ever reintroduced, this decision must be revisited first)

## 2026-12-19 — Explorer metadata is cached and refreshed only by hand
- **Decision:** The object explorer and search use a per-profile name index and listing cache stored in local SQLite. Nothing refreshes automatically or on an interval: the first expand or search with no cache fetches once, and after that only the user's Refresh action queries the server. Table details and definitions fetch live when opened.
- **Why:** User decision. Their ClickHouse has ~200k tables and `system.tables` is slow at that size; DataGrip's interval refresh is unwanted.
- **Rejected:** Interval or background refresh; server-side search per keystroke over `system.tables`.
- **By:** user
- **Replaces:** none
- **Check:** none

## 2026-12-19 — Explorer metadata loads only for the databases selected per connection
- **Decision:** The explorer reads metadata only for the databases the user selected for a connection (the tree's database picker; default = the connection's default database; "All databases" = all, including future ones, still read database by database). ClickHouse `/search` and `POST /index/refresh` take `databases=a,b,c` or `allDatabases=1`: a search builds only the requested databases that have no saved slice, refresh rebuilds only the requested ones, slices of unselected databases stay on disk unused, and no request without a scope means "everything". Search, the tab database selector and "new tab" entry points offer only selected databases. `/databases` (names only) stays unscoped.
- **Why:** User decision. Their ClickHouse has ~200k tables and `system.tables` is slow at that size, so reading unselected databases is the costly part.
- **Rejected:** Building the whole connection's index on the first search; revealing a hidden database from a search hit (results can no longer come from unselected databases); deleting the slices of unticked databases.
- **By:** user
- **Replaces:** none
- **Check:** `internal/core` TestSearchFetchesOnlyTheSelectedDatabases, TestRefreshRebuildsOnlyTheRequestedDatabases, TestInterruptedBuildIsResumedForTheRequestedSetOnly; `web/dev/mock-explorer.mjs` index log asserted by `uitest/scope.mjs`

## 2026-12-19 — Dump import/export runs the real psql / pg_dump binaries
- **Decision:** Postgres dump restore runs the external `psql` (plain-SQL dumps with `COPY … FROM stdin` need it) and `pg_restore` for custom/directory archives; dump export runs `pg_dump`. dbpad finds them (configured path, then Homebrew `postgresql@17/16`, Postgres.app, `PATH`), passes the password only through the `PGPASSWORD` environment variable, and never reimplements dump parsing. Grid/result data export (CSV/TSV/JSON/SQL INSERT/Markdown) is done by dbpad itself, server-side, streamed to a file chosen in a native save dialog.
- **Why:** User asked for import "using psql dump" (DataGrip-made). `pg_dump` output is only fully supported by `psql`/`pg_restore`.
- **Rejected:** Parsing dumps in Go; uploading dump files through the web view.
- **By:** user (psql import), AI, accepted by user (binary discovery, grid export)
- **Replaces:** none
- **Check:** none

## 2026-12-19 — SQL formatting uses the sql-formatter library, lazy-loaded
- **Decision:** Console reformatting (Cmd+Alt+L) uses the `sql-formatter` npm package, loaded on first use, with a token-level safety check that refuses any result that changes more than whitespace/keyword case.
- **Why:** User asked for a SQL formatter; writing one for Postgres and ClickHouse is not worth it; lazy loading keeps startup memory unchanged.
- **Rejected:** A hand-written formatter; server-side formatting.
- **By:** AI, accepted by user
- **Replaces:** none
- **Check:** web/src/components/format/*.test.ts (semantics-preserving cases)

## 2026-12-19 — Consoles are saved as .sql files in the data dir
- **Decision:** Every query console is a plain UTF-8 `.sql` file at `<dataDir>/consoles/<connection id>/<console name>.sql` (default data dir `~/Library/Application Support/dbpad`, `-data-dir` changes it), named `console`, `console_1`, … per connection, with a sidecar `.consoles.json` (id, file, database, createdAt, lastOpenedAt; temp + fsync + rename, 0600; files 0600, folders 0700). Go owns the files (`internal/consoles`, `/api/consoles/*`); console ids are opaque and the client never sends a path; names are validated (no `/`, `\`, `..`, leading dot, control characters, > 100 characters) and every path is checked to stay inside the connection's folder. The UI autosaves (500 ms debounce, flush on tab switch/close/blur/quit, local fallback copy while a save fails). Closing a console whose text is whitespace-only deletes it; otherwise it is saved and kept, and reopened from a "Consoles" list per connection. Deleting a console moves the file to `<dataDir>/consoles/.trash/`; deleting a connection moves its folder to `.trash/<connection id>-<timestamp>`; trash older than 30 days is pruned at startup. An outside edit is detected by modification time (409 with the disk text: reload or keep mine). `<table> DDL` and table tabs are not saved.
- **Why:** User asked to start saving consoles and to delete a console that is closed empty, as DataGrip does. Plain files can be read, edited and backed up outside dbpad.
- **Rejected:** Keeping SQL in webview localStorage (lost with the webview data, invisible outside the app); storing consoles in SQLite (not editable outside); deleting files outright instead of trashing them.
- **By:** user (save consoles, delete when closed empty, DataGrip reference); AI, accepted by user (file layout, sidecar, trash, conflict handling)
- **Replaces:** none
- **Check:** `internal/consoles/consoles_test.go`, `internal/server/consoles_test.go`, `web/src/state/consoleModel.test.ts`; `uitest/consoles.mjs`

## 2026-12-19 — SQL formatter is dbpad's own, matched to DataGrip's output
- **Decision:** Reformatting uses dbpad's own token-based formatter whose expected output comes from DataGrip's command-line formatter (golden files in web/src/components/format/golden), for Postgres and ClickHouse; the token-level safety check still refuses any result that changes more than whitespace/keyword case.
- **Why:** User wants DataGrip's layout (e.g. indented ALTER actions with aligned column types); sql-formatter cannot produce it.
- **Rejected:** Keeping sql-formatter; post-processing its output.
- **By:** user
- **Replaces:** 2026-12-19 — SQL formatting uses the sql-formatter library, lazy-loaded
- **Check:** web/src/components/format golden test (exact match per file)

## 2026-12-19 — Redis module: go-redis, single server, guarded commands
- **Decision:** Redis support uses `github.com/redis/go-redis/v9` (tests: `github.com/alicebob/miniredis/v2`, test-only), single server only (no Cluster), one client per profile + database index (never `SELECT` on a shared connection). Keys are listed with `SCAN` only (never `KEYS`). Read-only profiles run only an allowlist of read commands; on writable profiles destructive or blocking commands (`FLUSHALL`, `FLUSHDB`, `KEYS`, `CONFIG SET`, …) need the profile name typed, and edits on prod need the key name typed, both enforced server-side (428). Contract: `docs/api.md` "Redis".
- **Why:** The user runs single-server Redis with ~100k keys; Redis has no per-client read-only mode, so the app must guard; miniredis lets the tests run without Docker.
- **Rejected:** Redis Cluster support now (not used); a Docker-only test setup (Docker is often off on this Mac).
- **By:** user (single server, key count, dependencies approved), AI design accepted by user
- **Replaces:** none
- **Check:** `internal/source/redis` tests for the allowlist, the dangerous list and the 428 paths.

## 2026-12-20 — One grid filter: the WHERE text, values as escaped literals
- **Decision:** The grid has one filter, the free-text WHERE bar. The column funnel writes `<column> <op> <literal>` terms into it (replacing that column's earlier top-level term, keeping the rest as typed) instead of separate chips with bound `dbpad_f<n>` parameters. Values are interpolated as SQL literals by `web/src/components/sqlLiterals.ts` (Postgres `'…'` with `'` doubled, assumes `standard_conforming_strings=on`, `E'…'` for line breaks; ClickHouse backslash escapes). Foreign-key navigation writes its WHERE the same way. Go-side parameters stay bound.
- **Why:** The user: "where and filters are the same thing" (DataGrip behaviour). The WHERE text is already arbitrary user SQL on the same session with the same read-only guard, so literals add no access; the risk is an escaping bug breaking a query, covered by unit tests.
- **Rejected:** keeping bound parameters behind a visible WHERE text (the text would not be the query that runs).
- **By:** user (one filter); AI (literals), stated to the user
- **Replaces:** none (narrows design safety rule 4 to the Go side)
- **Check:** `web/src/components/sqlLiterals.test.ts`, `whereTerms.test.ts`, `dev/mock-where.test.mjs`.

## 2026-12-22 — Bulk runs: sequential by default, parallel on capped worker sessions
- **Decision:** Several statements (Run all, or a selection) run as one batch: one at a time on the tab's session (default) or in parallel on separate worker sessions, 2–8 per run (default 4) and at most 8 running per connection across tabs. Parallel statements share no transaction, `SET` values or temp tables; a batch with session statements, or a tab with an open transaction, runs one at a time. On failure: stop (default) or skip; skip still stops when a failure leaves a transaction open or the session was reset. One confirmation per batch for writes in parallel or on a writable prod connection. Results of only the last 10 row-returning statements are kept; a run report lists every statement.
- **Why:** The user runs 100s of statements per console and wants parallelism under control. A session runs one statement at a time, so parallel needs its own connections; continuing past a broken transaction could silently lose changes.
- **Rejected:** parallel on the tab's session (impossible); a result tab per statement (memory); cancelling running statements when another fails.
- **By:** user (modes, limit, skip setting, report); AI (sessions, fallback, limits, confirmation), stated to the user
- **Replaces:** none (extends "each editor tab is its own server session")
- **Check:** `web/src/state/batchRun.test.ts`, `statementKind.test.ts`, `runSettings.test.ts`.

## 2026-12-23 — ClickHouse writes in a console are shown and confirmed
- **Decision:** On a writable ClickHouse connection, a console statement that changes data or tables is shown and confirmed before it runs. A bulk run asks once for the whole run, listing its data-changing statements, also when it runs one at a time. Reads, session statements (`SET`, `USE`, temporary tables) and read-only connections are not asked. Single Postgres statements are not asked.
- **Why:** The 2026-12-19 rule promised this for all ClickHouse writes, but the console never did it; ClickHouse has no rollback.
- **Rejected:** a confirmation per statement in a bulk run.
- **By:** user (confirm single statements); AI (bulk runs too), stated to the user
- **Replaces:** none (extends the confirmation rule of "Bulk runs: sequential by default, parallel on capped worker sessions")
- **Check:** `web/src/state/statementKind.test.ts`, `writePreview.test.ts` (which statements count, and the preview; the dialog itself has no committed test).

## 2026-12-23 — Open source under Apache-2.0, bundle ID tech.avinya.dbpad
- **Decision:** dbpad is open source under Apache-2.0. The bundle ID is `tech.avinya.dbpad`. The repo holds no company, customer or real infrastructure names; earlier entries were reworded for that. `THIRD_PARTY_NOTICES.txt` lists the licences of everything bundled and ships inside the app with `LICENSE`.
- **Why:** The user is publishing the app. Apache-2.0 is permissive, includes a patent grant and does not grant rights to the name.
- **Rejected:** MIT (no patent or name clause).
- **By:** user (open source, bundle ID, no company references); AI (Apache-2.0), accepted by user
- **Replaces:** none
- **Check:** none

## 2026-12-23 — One design system, modelled on JetBrains Int UI
- **Decision:** The UI follows Int UI's structure, sizes and light and dark palettes, on macOS and Linux alike, built from dbpad's own components on Tailwind. Accent, logo and icons (Lucide) are dbpad's own. Platform differences stay in one file (`web/src/platform.ts`).
- **Why:** Int UI is made for dense database tools and looks at home on both systems; one design is one thing to build and test.
- **Rejected:** Apple HIG (foreign on Linux), Material and Fluent (too roomy, tied to other platforms), a separate design per platform (double the work), a component library.
- **By:** user (Int UI); AI (one system, own components), accepted by user
- **Replaces:** none
- **Check:** `web/src/themeUsage.test.ts` (no fixed colours in components, every colour has a light and a dark value).

## 2026-12-23 — A saved password can be shown and copied
- **Decision:** The connection form can show a saved password, and a connection can be copied as a URL with or without it. The UI asks Go for the password only on that click.
- **Why:** People need to reuse a connection in another tool; the owner of the Mac can already read the entry in Keychain Access.
- **Rejected:** Sending passwords with the profile list (every screen would hold them).
- **By:** user
- **Replaces:** none
- **Check:** `TestPasswordEndpoint` (the profile list never contains a password).

## 2026-12-24 — S3 connections query Parquet files in place; DuckDB runs the SQL
- **Decision:** An S3 connection is a bucket or a folder of one. The sidebar lists its folders and files; a Parquet file, or every Parquet file under a folder, opens as a table tab with the usual WHERE and ORDER BY bars, and consoles run SQL over them. A table name is a path under the connection's folder (`"scraping/dt=2026-01-01"`, `'scraping/*/part-*.parquet'`). Statements run in an in-memory DuckDB that reads the bucket through its `httpfs` extension. dbpad's own Go engine (`internal/sqlengine`, `internal/parquetscan`) is kept behind a per-connection switch, "dbpad engine (experimental)".
- **Why:** Scraping backups are stored as Parquet and were tedious to read. DuckDB is the proven engine for this; the Go engine was written first and gives the same answers on the test files, but is young.
- **Rejected:** ClickHouse's `s3()` function (the server needs access to the bucket and every read adds load to it); only the Go engine (not proven enough to be the default).
- **By:** user (S3 explorer, SQL); repo owner (DuckDB as the default, the Go engine as experimental); AI (design)
- **Replaces:** the S3 sketch under "Later: more sources" in `docs/design.md` for the parts built here
- **Check:** `internal/source/s3files/source_test.go` (both engines against a stand-in S3), `internal/parquetscan/scan_test.go`, `internal/sqlengine/engine_test.go`.

## 2026-12-24 — S3 connections can only read
- **Decision:** On an S3 connection DuckDB accepts one statement at a time, and only one that starts with SELECT, WITH, FROM, VALUES, TABLE, DESCRIBE, SHOW, SUMMARIZE, EXPLAIN, PIVOT or UNPIVOT; an EXPLAIN or DESCRIBE that contains a changing command is refused too. DuckDB's access to the local disk is switched off after start-up, and its extension folder is dbpad's own. Credentials come from the AWS SDK (named profile, default chain or an access key whose secret is in the Keychain) and are handed to DuckDB as a temporary secret that is never written to disk or shown in an error.
- **Why:** DuckDB itself can write (`COPY … TO 's3://…'`) and read local files; the safety rules of the app apply to this connection kind as well.
- **Rejected:** Trusting the bucket's IAM policy alone (the same credentials are often allowed to write).
- **By:** AI, following the existing safety rules
- **Replaces:** none
- **Check:** `TestErrorsSayWhatToDo` (COPY, EXPLAIN ANALYZE COPY, several statements and a local file read are refused).

## 2026-12-30 — On S3, CSV, TSV and JSON files are tables too; other files get a preview
- **Decision:** `.csv`, `.tsv`/`.tab` and `.json`/`.jsonl`/`.ndjson` files (also `.gz` or `.zst`) open as tables through DuckDB, like Parquet. A folder or a `*` pattern is one table of one format: the first present of Parquet, CSV, TSV, JSON. A CSV, TSV or JSON table spans at most 1000 files. CSV is read with fixed quoting, padding of short rows and a single-threaded reader; a row that still does not fit is an error, never skipped. Large CSV and TSV tables (over 8 MiB, 1 MiB compressed) are typed from their first rows; whole-number and date columns are checked while reading, and a value that does not fit makes the statement run again with types from all of the data. JSON is always typed from all of its data. Any other file opens in a read-only preview: text up to 1 MB, images up to 20 MB; SVG and HTML only as text. dbpad's experimental engine stays Parquet only.
- **Why:** Most files in the buckets are CSV. DuckDB's own CSV defaults silently dropped the header and rows of files with uneven rows, and padding with the parallel reader miscounted rows with quoted line breaks. DuckDB has to open every file to line up columns by name, hence the file limit. DuckDB rounds a late 1.5 in a sampled whole-number column to 2 and leaves out JSON keys that first appear after its sample, both without an error. Rendering a bucket's SVG or HTML would run its scripts inside the app.
- **Rejected:** skipping unreadable rows (hides bad data); mixing formats in one table; Excel, Avro and ORC (not in the bundled DuckDB).
- **By:** user (CSV and common file types); AI (design), shown to the user before building
- **Replaces:** the Parquet-only part of "S3 connections query Parquet files in place; DuckDB runs the SQL" (2026-12-24)
- **Check:** `internal/source/s3files/duck_test.go`, `duck_s3_test.go`, `formats_test.go`.

## 2027-01-01 — AI access through a local MCP server, opt-in per person and connection
- **Decision:** AI tools reach connections through `dbpad-mcp`, a separate stdio program shipped in the app and built on `internal/aitools`; it opens no port. v1 covers Postgres and ClickHouse. Access is off until the person turns it on for a connection; that choice is stored in their own `settings.yaml`, never in a profile file. It uses the official MCP Go SDK (new dependency).
- **Why:** One safe way in for every AI client, without a second copy of the connection, keychain and safety code. A shared team file must not open someone's databases to an AI provider.
- **Rejected:** a separate repository (Go cannot import `internal/`, and the safety code would drift); a chat panel first; a network listener.
- **By:** user (AI access built into dbpad, MCP), AI (separate program, opt-in per person), accepted by user
- **Replaces:** none
- **Check:** `internal/aitools` TestAccessIsOptInAndLive; `cmd/dbpad-mcp` TestOverStdio

## 2027-01-01 — AI statements are guarded, and connect as a read-only database user
- **Decision:** A connection can have a second, read-only database user; AI access connects as that user, and production connections require one. Every AI statement is a single reading statement in server-enforced read-only mode with a time, row and scan limit, also on writable connections, and is recorded in the history as AI.
- **Why:** The read-only mode of the editor is an accident guard: a write got through after `set_config()`, and on ClickHouse `url()` and `SETTINGS` still worked. Database rights are the only real boundary; the checks are a backstop.
- **Rejected:** relying on SQL checks alone; writes by AI tools.
- **By:** user (read-only user per connection), AI (guard, required on production), accepted by user
- **Replaces:** none
- **Check:** `internal/source/pg/guarded_test.go`, `internal/source/ch/guarded_test.go`, `internal/aitools` TestPostgresAsReadOnlyUser

## 2027-01-01 — AI tools may list tables of any one database they name
- **Decision:** The AI tools list and describe tables only within one named database (or the connection's default), read live and not written to the explorer's cache. They do not know which databases are selected in the sidebar.
- **Why:** The selection is UI state the separate program cannot see; the rule exists to avoid server-wide catalog reads, which this keeps.
- **Rejected:** server-wide listings; sharing the explorer's cache (it belongs to the main user, who may see more).
- **By:** AI, shown to the user before building
- **Replaces:** none (an exception, for AI tools only, to loading metadata only for selected databases)
- **Check:** none

## 2027-01-01 — Outside production, AI access may use the connection's own user
- **Decision:** The read-only user is required only on production connections. On development and local ones the form offers "Same user" (the default) or "Read-only user". The form asks for the user once AI access is turned on, and does not save a chosen or required read-only user left empty.
- **Why:** A second database user is not worth setting up for a development or local database.
- **Rejected:** falling back to the connection's own user silently when the field is empty.
- **By:** user
- **Replaces:** none (spells out "AI statements are guarded, and connect as a read-only database user")
- **Check:** `web/src/state/aiAccess.test.ts`

## 2027-01-01 — The in-app chat is an MCP client of dbpad-mcp and uses the user's own Claude API key
- **Decision:** The chat panel calls the Claude API directly (official Go SDK, new dependency; Claude Opus 5.6) with an API key each user enters, kept in the Keychain. Its tools come from a `dbpad-mcp` process dbpad starts, and it can use all connections with AI access on. Chats are kept in memory only.
- **Why:** One way in for all AI tools, so the limits cannot differ. Everyone who installs dbpad can use it. Questions often need more than one connection. Query results should not pile up on disk.
- **Rejected:** calling `internal/aitools` directly (a second way in); one connection per chat; running the installed Claude Code; several providers; Anthropic-hosted agents (keep the session, with query results, on their side).
- **By:** user (API key, several connections, only through MCP); AI (model, memory only), shown to the user while building
- **Replaces:** none
- **Check:** `internal/aichat/aichat_test.go`

## 2027-01-01 — Chats are saved until the user deletes them, and the user picks the model
- **Decision:** Chats are saved in the local SQLite store (`chats`, `chat_turns`), unencrypted and including the query results Claude received, until the user deletes them; deleting overwrites the data (`secure_delete`, log truncated). There can be many chats, each with its own model from Anthropic's model list; Claude Opus 5.6 is only the default.
- **Why:** The user keeps one chat per piece of work and wants to come back to it.
- **Rejected:** chats in memory only; a fixed model.
- **By:** user (saved until deleted, several chats, any Anthropic model); AI (SQLite store, overwriting on delete), told to the user
- **Replaces:** the "in memory only" and single-model parts of "2027-01-01 — The in-app chat is an MCP client of dbpad-mcp and uses the user's own Claude API key"
- **Check:** `internal/aichat/aichat_test.go` (TestChatsAreSavedUntilDeleted)

## 2027-01-01 — The chat can also use OpenAI
- **Decision:** The chat has two providers, Anthropic and OpenAI, each with the user's own key in the Keychain; models are listed per provider. OpenAI is used through its official Go SDK (new dependency) and the Responses API with `store: false`. Each turn is saved in its provider's format and translated, without reasoning, when another provider continues the chat.
- **Why:** The user wants to use either. Query results should not be stored at OpenAI more than necessary. Keeping each provider's own format lets its models reuse their reasoning.
- **Rejected:** one common format for all turns (loses reasoning); starting a new chat for each provider; OpenAI's stored conversations.
- **By:** user (OpenAI, models listed by provider); AI (SDK, `store: false`, switching within a chat), told to the user before building
- **Replaces:** the rejection of several providers in "2027-01-01 — The in-app chat is an MCP client of dbpad-mcp and uses the user's own Claude API key", and "from Anthropic's model list" in "2027-01-01 — Chats are saved until the user deletes them, and the user picks the model"
- **Check:** `internal/aichat/openai_test.go`

## 2027-01-01 — AI access covers Redis and S3
- **Decision:** AI access also works for Redis and S3. On Redis there are only typed tools (list databases and keys, read one key), no commands. On S3 the tools list, describe and read files and run DuckDB SQL, only inside the connection's own bucket and folder. Production needs a read-only user there too: a Redis ACL user, or a read-only S3 access key. `dbpad-mcp` therefore contains DuckDB.
- **Why:** The user wants the AI to reach every kind of source. Some Redis commands that only read show the server's password (`CONFIG GET`) or hold it up (`HGETALL` on a large key). An AWS login often reaches far more than the one folder the user opened.
- **Rejected:** a tool for read-only Redis commands; the app's own S3 opener; dbpad's experimental SQL engine for AI tools; no read-only key on S3 because dbpad only reads there.
- **By:** user (Redis and S3); AI (the limits, DuckDB in `dbpad-mcp`), told to the user before building
- **Replaces:** none (extends "AI statements are guarded, and connect as a read-only database user")
- **Check:** `internal/source/s3files/confined_test.go`, `internal/aitools/keysfiles_test.go`

## 2027-01-01 — AI tools can search the query history
- **Decision:** `dbpad-mcp` has a `search_history` tool: statement, time, duration, row counts, error and who ran it, for the user's own runs and those of AI tools, on connections with AI access on. Results are not in the history and so not in the answer. Statements and errors that could contain a password or key are left out, by pattern. Reading the history is not recorded in it. The in-app chat gets the tool too, because it uses the same program.
- **Why:** The user wants Claude Code to use earlier queries. What it reads goes to the AI provider, and statements can contain credentials (`CREATE USER`, `s3('…', key, secret)`).
- **Rejected:** the history of every connection (would pass by the switch per connection); SQL on the history database (it also holds the chats and cached listings); masking only the secret within a statement (one missed form shows it).
- **By:** user (access to the history); AI (the limits), told to the user before building
- **Replaces:** none
- **Check:** `internal/aitools/history_test.go`

## 2027-01-01 — The chat can use the installed Claude Code instead of an API key
- **Decision:** Claude Code is a third chat provider. dbpad runs the user's own, unmodified `claude --print`, signed in by the user in Claude Code itself. It is off until the user turns it on. The run has no built-in tools, only `dbpad-mcp`, ignores the user's Claude Code settings, and saves no session; the chat stays in dbpad's store and is sent again as text with each question.
- **Why:** The user wants the chat on their Claude plan instead of API billing. Anthropic's legal page does not let other apps offer a Claude.ai login or handle its credentials, but leaves users free to sign in to the unmodified Claude Code with their plan; whether an app may start it for them is not said outright.
- **Rejected:** reading Claude Code's token to call the API (against the terms); the Agent SDK with a plan login (needs approval); `--resume` sessions (query results would stay in Claude Code's own files after a chat is deleted here).
- **By:** user (Claude Code in the chat); AI (isolation, no sessions, off by default), told to the user before building
- **Replaces:** none (extends "2027-01-01 — The chat can also use OpenAI")
- **Check:** `internal/aichat/claudecode_test.go`

## 2027-01-02 — A hand-written changelog, checked by the build
- **Decision:** `CHANGELOG.md` has a section for every version, written for users. Changes are collected under "Unreleased", and a version bump turns that into the new section. The Mac and Windows builds stop when the version in `VERSION` has no entries.
- **Why:** versions had no record of what changed, and 1.1.0 and 1.2.0 had no tag or release.
- **Rejected:** generating it from commit messages (too short to tell a user anything).
- **By:** user
- **Replaces:** none
- **Check:** `scripts/check-changelog.sh`

## 2027-01-02 — dbpad-mcp can read only the passwords AI access needs
- **Decision:** the AI tools get the keychain only through a filter: for connections with AI access on, the read-only user's password, or the connection's own where it has no read-only user and is not production. Everything else, the chat's API keys included, is refused. Turning on AI access with a new read-only user asks the server (Postgres, ClickHouse, Redis) what the user may change, and warns when it can write; the user may go on.
- **Why:** the user wants AI tools never to get the real credentials. A mistake in the tools' code must not reach them, and a "read-only" user is often not one.
- **Rejected:** requiring a read-only user for every connection (offered, the user did not take it, so dev and local may still use the connection's own); testing with a real write (could change data), so S3 keys are not checked and the form says so; Redis gets only write commands with an invalid argument, which change nothing.
- **By:** user (the filter and the check); AI (the exception for dev and local, a warning instead of a refusal)
- **Replaces:** none
- **Check:** `internal/aitools/secrets_test.go`, `writerights_test.go` in `internal/source/pg`, `internal/source/ch` and `internal/source/redis`
