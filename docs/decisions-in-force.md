# dbpad decisions in force

## Stack
- Go backend (`pgx`, `clickhouse-go` v2), Wails v2 on the system webview, CodeMirror 6, TanStack virtual grid, SQLite local state, Keychain for passwords. (2026-12-19)

- One design system on macOS and Linux, light and dark: rounded panes floating on one canvas that continues into the title bar, periwinkle accent and mint/violet from the logo; colours only in `web/src/theme.css`. (2026-12-23)

## Scope
- v1 is Postgres, ClickHouse and Redis; SQL completion is name-based, no parser-based intelligence; Kafka/AutoMQ and S3 come later as new source kinds. (2026-12-19)
- ClickHouse 25.8 is the only supported ClickHouse version. (2026-12-19)

## Publishing
- Open source under Apache-2.0, bundle ID `tech.avinya.dbpad`; no company, customer or real infrastructure names in the repo; bundled licences ship in `THIRD_PARTY_NOTICES.txt`. (2026-12-23)

## Structure
- Dump restore/export runs external `psql`/`pg_restore`/`pg_dump` (password via `PGPASSWORD` only); `pg_dump` must be >= the server's major version. Result data export is done by dbpad, server-side, to a native-dialog file. (2026-12-19)
- Explorer metadata (name index, listings) is cached in local SQLite and refreshed only by the user; no interval or background refresh; `system.tables` is always queried per database. (2026-12-19)
- Explorer metadata (listings, name index, search, refresh) is loaded only for the databases the user selected per connection; unselected databases are never fetched. (2026-12-19)
- No app-level auth: the UI calls the Go handler in-process (no network listener); auth is per connection via database credentials. (2026-12-19)
- Each source kind is a module depending only on the shared core; modules never import each other. (2026-12-19)
- Connection profiles (no secrets) come from a shared team config plus a personal file; credentials stay per person (Keychain, AWS credential chain). (2026-12-19)

- Console SQL formatting (Cmd+Alt+L) uses dbpad's own token-based formatter, whose layout is matched to DataGrip's command-line formatter output (goldens in `web/src/components/format/golden`), behind a token-level safety check; a result that changes more than whitespace/keyword case is refused, never applied. (2026-12-19)

## Sessions
- Each editor tab is its own server session (transactions, SET, temp tables stay in the tab); ClickHouse defaults to HTTP with a server-side session_id; Postgres row caps use a cursor, never a cancel. (2026-12-19)
- Bulk runs go one at a time on the tab's session by default; parallel uses separate worker sessions (2-8 per run, at most 8 running per connection), never with session statements or an open transaction; "skip" still stops on a broken transaction or lost session. (2026-12-22)

## Safety
- ClickHouse data-changing statements are always previewed and confirmed, in the console too (once per bulk run; 2026-12-23); Postgres edits are transactional and abort unless each UPDATE/DELETE hits exactly one row; for Redis, read-only profiles allow only an allowlist of read commands. (2026-12-19)
- Read-only profiles set server read-only mode and block statements that switch it off, but this is an accident guard; prod profiles need read-only DB users for real enforcement. (2026-12-19)
- Prod-tagged profiles default to read-only. (2026-12-19)
- The grid has one filter, the WHERE text; the column funnel writes escaped SQL literals into it (`sqlLiterals.ts`); everything sent from Go stays bound. (2026-12-20)

## Consoles
- Query consoles are saved as `.sql` files under `<dataDir>/consoles/<connection id>/` (Go owns them, autosave from the UI); a console closed while whitespace-only is deleted, deleted consoles and connections go to `.trash` (pruned after 30 days). (2026-12-19)

## Redis
- Redis: go-redis, single server, one client per database index, SCAN never KEYS; read-only = read allowlist; destructive commands and prod edits need a typed confirmation, enforced server-side. (2026-12-19)

## S3
- S3 connections browse a bucket and query its files in place; DuckDB runs the SQL, dbpad's own Go engine is a per-connection experimental switch; a table name is a path under the connection's folder. (2026-12-24)
- On S3, Parquet, CSV, TSV and JSON files are tables; a folder or pattern is one table of one format (the first present, in that order), and a CSV, TSV or JSON table spans at most 1000 files. Rows or columns are never dropped silently: a file that cannot be read is an error. Other files get a size-capped read-only preview; SVG and HTML are shown as text only. (2026-12-30)
- S3 connections can only read: one read statement at a time, DuckDB's local disk access off, credentials from the AWS SDK as a temporary DuckDB secret. (2026-12-24)

