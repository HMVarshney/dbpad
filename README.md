# dbpad

A light, native macOS client for **Postgres**, **ClickHouse**, **Redis** and **files on S3** (Parquet, CSV, TSV, JSON), built to stay small in memory and careful around production databases. Written in Go ([Wails](https://wails.io) v3) with a Preact UI rendered by the system WebKit: no Electron, no JVM.

![A console with a query result and the object explorer](docs/images/console.png)

- **Platform:** macOS 13 or later, Apple Silicon and Intel. A Windows 10/11 (x64) build can be made from the source but is untested so far; there is no Linux build.
- **Databases:** Postgres, ClickHouse 25.8 (other versions may work but are not supported) and single-server Redis.
- **Status:** early (1.0.x). It works against production databases every day, but expect rough edges.

## Features

- **Consoles**: SQL editor (CodeMirror) with run statement / run all / cancel, saved automatically as `.sql` files.
- **Batch runs**: run hundreds of statements from one console, one at a time or up to 8 in parallel, stopping or skipping on failure, with a report of what succeeded and failed.
- **Explain**: query plans for Postgres and ClickHouse, and `EXPLAIN ANALYZE` for Postgres reads.
- **Table tabs**: open any table from the explorer to get a grid with `WHERE` and `ORDER BY` bars, column filters and header sorting.
- **Result grid**: virtualized (100k rows × 50 columns ≈ 220 MB), column resize/auto-fit, rectangular selection and copy, SUM of selected numbers, value viewer.
- **Row editing** (Postgres): edit, add and delete rows; changes are previewed and applied in one transaction.
- **Foreign-key navigation** (Postgres): Cmd+click a key value to open the referenced row, or list the rows referencing it.
- **Object explorer**: databases, schemas, tables, views, functions, columns and keys, with a fast search that stays until you clear it. Pick which databases each connection shows; metadata is loaded only for those. Nothing refreshes by itself: listings are cached and refreshed only when you click Refresh.
- **SQL formatter** (Cmd+Alt+L) for Postgres and ClickHouse, with a layout close to DataGrip's.
- **Import / export**: restore and create Postgres dumps (`psql` / `pg_restore` / `pg_dump`), export results as CSV, TSV, JSON, JSONL, SQL INSERTs or Markdown.
- **Redis** (single server): databases and keys grouped by `:` prefix (listed with `SCAN`, never `KEYS`), key pattern search, key tabs per type (string, hash, list, set, sorted set, stream) with TTL, memory and encoding, edits previewed as the exact commands, and a Redis console (Cmd+Enter runs the current line).
- **S3** (read-only): browse a bucket's folders and files, open a Parquet, CSV, TSV or JSON file (or a whole folder of them) as one table (folders like `dt=2026-01-01` become columns), filter and sort it like any table, and run SQL over files in a console. CSV, TSV and JSON may be `.gz` or `.zst` compressed. Text files, logs and images open in a read-only preview. DuckDB runs the statements; credentials come from your AWS login, a named AWS profile or an access key.
- **Safety for production**: connections marked prod are read-only by default, ClickHouse statements that change data are shown and confirmed first, committing edits on prod requires typing the table name, restoring a dump into prod requires typing the database name. Redis: read-only connections run only read commands; `FLUSHALL`, `FLUSHDB`, `KEYS`, `CONFIG SET` and similar need the connection name typed, and prod key edits need the key name typed.

![The report after running many statements](docs/images/run-report.png)

Planned: CSV import, a Kafka browser.

**Read-only is a guard against accidents, not a security boundary.** For production, connect with a database user that only has read access.

## Install

**From a `.dmg`:** open `dbpad-<version>.dmg`, drag dbpad onto Applications and follow `Install.txt` inside it.
Until the app is signed with an Apple Developer ID, the first launch is blocked once: open **System Settings →
Privacy & Security → Open Anyway** (or run `xattr -dr com.apple.quarantine /Applications/dbpad.app`).
Runs on macOS 13 or later, Apple Silicon and Intel. Dump import/export needs `brew install libpq`.

**From source:** see [BUILD.md](BUILD.md). In short (Xcode Command Line Tools, Go 1.26, Node 20, pnpm 10):

```bash
git clone https://github.com/HMVarshney/dbpad.git && cd dbpad
pnpm --dir web install
scripts/build-app.sh          # -> build/darwin/dbpad.app (universal: Apple Silicon + Intel)
scripts/package-dmg.sh        # -> dist/dbpad-<version>.dmg
```

The version comes from `VERSION`. `DBPAD_ARCHS=arm64` builds a faster single-architecture app for local use.

### Signing and notarization (no warnings on other Macs)

Needs a "Developer ID Application" certificate (Apple Developer Program) in the Keychain and a notarization
profile created once with `xcrun notarytool store-credentials`. Then:

```bash
DBPAD_SIGN_IDENTITY="Developer ID Application: <Company> (<TEAMID>)" scripts/build-app.sh
DBPAD_SIGN_IDENTITY="Developer ID Application: <Company> (<TEAMID>)" DBPAD_NOTARY_PROFILE=<profile> scripts/package-dmg.sh
```

## Using it

Start with **New connection** in the explorer. Passwords are stored in the macOS Keychain, never in files.

| Shortcut              | Action                                             |
| --------------------- | -------------------------------------------------- |
| Cmd+Enter             | Run the statement at the cursor (or the selection) |
| Cmd+Shift+Enter       | Run all statements                                 |
| Cmd+.                 | Cancel the running query                           |
| Cmd+Alt+L             | Format the selection, or the whole console         |
| Cmd+T                 | New console for the current connection             |
| Cmd+W                 | Close the tab                                      |
| Cmd+Shift+F / Cmd+O   | Search the explorer                                |
| Cmd+click a key value | Open the referenced row                            |

### Where things are stored

Everything lives in `~/Library/Application Support/dbpad/`:

| Path                        | Contents                                                              |
| --------------------------- | --------------------------------------------------------------------- |
| `profiles.yaml`             | your connections (no passwords)                                       |
| `consoles/<connection id>/` | saved consoles (`.sql`); deleted ones go to `.trash` for 30 days      |
| `dbpad.db`                  | query history and cached explorer listings (SQLite)                   |
| `settings.yaml`             | app settings, e.g. `postgres_bin_dir`                                 |
| `dbpad.log`                 | errors and crash details; check it for private data before sharing it |

dbpad sends no telemetry. It connects only to the databases you add.

### Team connections

A read-only shared connections file can sit next to your own: `-shared-profiles <file>` or `DBPAD_SHARED_PROFILES=<file>`. Same format as `profiles.yaml`:

```yaml
profiles:
  - id: pg-prod
    name: Postgres prod
    kind: postgres # postgres | clickhouse | redis (database = index, e.g. "0")
    host: pg.internal
    port: 5432
    database: app
    user: readonly
    tls: true
    prod: true # prod connections are read-only unless read_only: false
```

## Development

```bash
go test ./...                     # Go unit tests
pnpm --dir web test               # UI unit tests (vitest)
pnpm --dir web build              # type-check + production UI bundle

# UI against a mock API (no databases needed), then open http://127.0.0.1:7457/
node web/dev/mock-server.mjs --seed
```

Integration tests need local throwaway Postgres and ClickHouse servers (never production); see `CLAUDE.md` for the exact commands.

To run the app with throwaway data next to your real one:

```bash
build/darwin/dbpad.app/Contents/MacOS/dbpad -personal-profiles /tmp/test-profiles.yaml -data-dir /tmp/dbpad-test
```

### Layout

| Path                                                                           | What                                                                  |
| ------------------------------------------------------------------------------ | --------------------------------------------------------------------- |
| `cmd/dbpad`                                                                    | app entry point (Wails window, native dialogs)                        |
| `internal/core`                                                                | profiles, source/session interfaces, session manager, explorer caches |
| `internal/source/pg`, `internal/source/ch`                                     | Postgres and ClickHouse modules                                       |
| `internal/server`                                                              | the HTTP API the UI talks to (in-process, no network listener)        |
| `internal/consoles`, `internal/store`, `internal/secrets`, `internal/profiles` | consoles, SQLite state, Keychain, connection files                    |
| `internal/dump`, `internal/dataexport`, `internal/jobs`, `internal/tools`      | dump import/export and result export                                  |
| `web/`                                                                         | Preact UI                                                             |
| `assets/logo/`                                                                 | logos; the build uses the newest `appicon*.png` for the app icon      |

### Docs

- `docs/design.md`: design and safety rules
- `docs/api.md`: the API contract between UI and Go
- `docs/decisions-in-force.md`: decisions that are in force (read before changing things); `docs/decisions.md` has the history
- `CLAUDE.md`: detailed conventions and notes for contributors and coding agents

## Support

Questions and bug reports: open a [GitHub issue](https://github.com/HMVarshney/dbpad/issues) or email
[varshney.hm@gmail.com](mailto:varshney.hm@gmail.com). Remove passwords, host names and real data from anything you send.

## Security

Please report vulnerabilities privately: see [SECURITY.md](SECURITY.md).

## License

Copyright 2026 the dbpad authors. Licensed under the [Apache License 2.0](LICENSE). Licences of bundled libraries and
fonts are in [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).

dbpad is not affiliated with or endorsed by JetBrains, ClickHouse, Redis or the PostgreSQL project. DataGrip is a
trademark of JetBrains s.r.o.; other names belong to their owners.

---

<p align="center"><b>An Avinya Creation ❤️</b></p>
