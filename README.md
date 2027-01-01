# dbpad

A light, native client for macOS and Windows for **Postgres**, **ClickHouse**, **Redis** and **files on S3** (Parquet, CSV, TSV, JSON), built to stay small in memory and careful around production databases. Written in Go ([Wails](https://wails.io) v3) with a Preact UI rendered by the system's own web view: no Electron, no JVM.

![A console with a query result and the object explorer](docs/images/console.png)

- **Platform:** macOS 13 or later, Apple Silicon and Intel. Windows 10/11 (x64): builds, but is untested so far. There is no Linux build.
- **Databases:** Postgres, ClickHouse 25.8 (other versions may work but are not supported), single-server Redis, and files on S3.
- **Status:** early (1.x); see the [changelog](CHANGELOG.md). It works against production databases every day, but expect rough edges.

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
- **AI access** (off by default): `dbpad-mcp` lets Claude Code and other MCP clients read the Postgres, ClickHouse, Redis and S3 connections you choose. It cannot change data. See [AI access](#ai-access).
- **Chat**: ask questions in plain language; a Claude or OpenAI model finds the tables, keys and files and reads them across the connections you opened to AI, and shows every statement. Type `#` to mention a table. Uses the Claude Code installed on your computer, or your own Anthropic or OpenAI API key.
- **Safety for production**: connections marked prod are read-only by default, ClickHouse statements that change data are shown and confirmed first, committing edits on prod requires typing the table name, restoring a dump into prod requires typing the database name. Redis: read-only connections run only read commands; `FLUSHALL`, `FLUSHDB`, `KEYS`, `CONFIG SET` and similar need the connection name typed, and prod key edits need the key name typed.

![The report after running many statements](docs/images/run-report.png)

Planned: CSV import, a Kafka browser.

**Read-only is a guard against accidents, not a security boundary.** For production, connect with a database user that only has read access.

## Install

### macOS

From a `.dmg`: open `dbpad-<version>.dmg`, drag dbpad onto Applications and follow `Install.txt` inside it.
Until the app is signed with an Apple Developer ID, the first launch is blocked once: open **System Settings →
Privacy & Security → Open Anyway** (or run `xattr -dr com.apple.quarantine /Applications/dbpad.app`).
Runs on macOS 13 or later, Apple Silicon and Intel. Dump import/export needs `brew install libpq`.

### Windows

1. Extract the whole zip (`dbpad-<version>-windows-x64.zip`) into one folder that stays there, e.g. `%LOCALAPPDATA%\Programs\dbpad`. Keep `dbpad-mcp.exe` next to `dbpad.exe`: the chat and AI access need it.
2. Open `dbpad.exe`. It is not signed, so SmartScreen warns the first time: **More info → Run anyway**.
3. If no window appears, install Microsoft's [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/) (part of Windows 11).

Dump import/export needs the Postgres command-line tools (`psql`, `pg_restore`, `pg_dump`).

### From source

See [BUILD.md](BUILD.md). In short, on a Mac (Xcode Command Line Tools, Go 1.26, Node 20, pnpm 10):

```bash
git clone https://github.com/HMVarshney/dbpad.git && cd dbpad
pnpm --dir web install
scripts/build-app.sh          # -> build/darwin/dbpad.app (universal: Apple Silicon + Intel)
scripts/package-dmg.sh        # -> dist/dbpad-<version>.dmg
scripts/build-windows.sh      # -> build/windows/dbpad-<version>-windows-x64.zip (needs: brew install mingw-w64)
```

The version comes from `VERSION`, and needs a section in `CHANGELOG.md`. `DBPAD_ARCHS=arm64` builds a faster single-architecture app for local use.

### Signing and notarization (no warnings on other Macs)

Needs a "Developer ID Application" certificate (Apple Developer Program) in the Keychain and a notarization
profile created once with `xcrun notarytool store-credentials`. Then:

```bash
DBPAD_SIGN_IDENTITY="Developer ID Application: <Company> (<TEAMID>)" scripts/build-app.sh
DBPAD_SIGN_IDENTITY="Developer ID Application: <Company> (<TEAMID>)" DBPAD_NOTARY_PROFILE=<profile> scripts/package-dmg.sh
```

## Using it

Start with **New connection** in the explorer. Passwords are stored in the macOS Keychain or the Windows Credential Manager, never in files. **Test connection** tries the connection before you save it, and the read-only user of AI access too.

On Windows, use Ctrl instead of Cmd.

| Shortcut              | Action                                             |
| --------------------- | -------------------------------------------------- |
| Cmd+Enter             | Run the statement at the cursor (or the selection) |
| Cmd+Shift+Enter       | Run all statements                                 |
| Cmd+.                 | Cancel the running query                           |
| Cmd+Alt+L             | Format the selection, or the whole console         |
| Cmd+T                 | New console for the current connection             |
| Cmd+W                 | Close the tab                                      |
| Cmd+Shift+F / Cmd+O   | Search the explorer                                |
| Cmd+L                 | Open or close the chat                             |
| Cmd+click a key value | Open the referenced row                            |

### Where things are stored

Everything lives in `~/Library/Application Support/dbpad/` (Windows: `%AppData%\dbpad\`):

| Path                        | Contents                                                              |
| --------------------------- | --------------------------------------------------------------------- |
| `profiles.yaml`             | your connections (no passwords)                                       |
| `consoles/<connection id>/` | saved consoles (`.sql`); deleted ones go to `.trash` for 30 days      |
| `dbpad.db`                  | query history, chats and cached explorer listings (SQLite)            |
| `settings.yaml`             | app settings, e.g. `postgres_bin_dir`, and which connections AI may use |
| `dbpad.log`                 | errors and crash details; check it for private data before sharing it |

dbpad sends no telemetry. It connects to the databases and buckets you add, to the AI provider you choose if you use the chat, and once to DuckDB's server to download its S3 extension when you first query a file on S3.

### Team connections

A read-only shared connections file can sit next to your own: `-shared-profiles <file>` or `DBPAD_SHARED_PROFILES=<file>`. Same format as `profiles.yaml`:

```yaml
profiles:
  - id: pg-prod
    name: Postgres prod
    kind: postgres # postgres | clickhouse | redis (database = index, e.g. "0") | s3 (database = bucket or bucket/folder)
    host: pg.internal
    port: 5432
    database: app
    user: readonly
    tls: true
    prod: true # prod connections are read-only unless read_only: false
    read_only_user: dbpad_ai # optional: what AI access connects as
```

## AI access

`dbpad-mcp` is a small [MCP](https://modelcontextprotocol.io) server that ships with dbpad. An AI client starts it; it talks over stdin and stdout, opens no port, and works without dbpad running.

1. Create a user that can only read. Production connections require one; for development and local ones you can choose **Same user** in the next step instead.

   ```sql
   -- Postgres
   CREATE ROLE dbpad_ai LOGIN PASSWORD '…';
   GRANT USAGE ON SCHEMA public TO dbpad_ai;
   GRANT SELECT ON ALL TABLES IN SCHEMA public TO dbpad_ai;

   -- ClickHouse (do not add "readonly = 1": it forbids the limits dbpad sets)
   CREATE USER dbpad_ai IDENTIFIED BY '…';
   GRANT SELECT ON example.* TO dbpad_ai;
   GRANT SELECT ON system.data_skipping_indices TO dbpad_ai; -- optional: lets describe_table show skip indexes
   ```

   On Redis (6 or later) it is an ACL user:

   ```
   ACL SETUSER dbpad_ai on >… ~* +@read -keys +ping +select +info
   ```

   On S3 it is an access key that is only allowed `s3:ListBucket` and `s3:GetObject` on the bucket: enter its key ID as the user and its secret as the password. A connection that uses an AWS login needs such a key of its own for AI access in production.

2. Edit the connection, turn on **AI access**, enter that user and click **Test connection**. It says whether the user can only read; if it can write, dbpad warns again when you save. S3 keys cannot be checked.
3. Add the server to your AI client, as below.

### Add it to Claude Code

macOS:

```bash
claude mcp add --scope user dbpad -- "/Applications/dbpad.app/Contents/MacOS/dbpad-mcp"
```

If dbpad is in your own Applications folder, use `"$HOME/Applications/dbpad.app/Contents/MacOS/dbpad-mcp"`.

Windows (PowerShell), with the folder you extracted dbpad into:

```powershell
claude mcp add --scope user dbpad "$env:LOCALAPPDATA\Programs\dbpad\dbpad-mcp.exe"
```

Then, on both:

```bash
claude mcp list                         # dbpad should be connected
claude mcp remove --scope user dbpad    # to remove it
```

Restart open Claude Code sessions; `/mcp` inside one shows dbpad's tools. `--scope user` makes it available in all your projects; leave it out to add it to the current folder only. If you moved dbpad, remove the server and add it again.

The connection form shows this command with the right path to copy. When dbpad uses a shared team file, copy it from there: it then also names that file (`-shared-profiles <file>`).

### Add it to another MCP client

Most clients take a JSON entry like this one. On Windows, write the full path with double backslashes: `"C:\\Users\\<you>\\AppData\\Local\\Programs\\dbpad\\dbpad-mcp.exe"`.

```json
{
  "mcpServers": {
    "dbpad": { "command": "/Applications/dbpad.app/Contents/MacOS/dbpad-mcp" }
  }
}
```

### What AI tools can do

On databases and S3, each call runs one reading statement with a 30 s limit, at most 1,000 rows and, on ClickHouse, at most 100 million rows read. On S3, AI tools see only the connection's own bucket and folder. On Redis they can list keys and read one key at a time, but not run commands. Every statement, and every key or file read, is kept in the history, marked **AI**. They can also search that history, including the statements you ran yourself on connections with AI access on (never their results); statements that could contain a password or key are left out, as far as dbpad can recognise them. **Query results are sent to the AI provider you use**, so open only connections whose data may go there.

`dbpad-mcp` reads only the passwords it needs: the read-only user's, or the connection's own where you chose **Same user**. Other programs on your computer are a different matter; see [SECURITY.md](SECURITY.md).

### Chat

Open the chat in the top bar (Cmd+L, or Ctrl+L on Windows) and enter an API key from [Anthropic](https://platform.claude.com/settings/keys), [OpenAI](https://platform.openai.com/api-keys) or both; keys are kept in your Keychain (Windows: Credential Manager). Or choose **Claude Code**: dbpad then runs the Claude Code installed on this computer with the account you are signed in to there, without an API key. It counts towards your Claude plan's limits, gets only dbpad's read-only tools and none of your Claude Code settings, and keeps no session of its own. dbpad never reads its login. It finds Claude Code installed with Anthropic's installer, npm, pnpm, Homebrew, nvm, Volta or Bun; if it does not, you can enter the path. Type `#` and part of a table's name to pick the table, or leave the partial name for the AI to match. The chat can use every connection with AI access on, several at once, and starts the same `dbpad-mcp`, so the same limits apply. SQL it suggests is only ever put into a console; you run it. Keep as many chats as you like, one per piece of work, and pick any model your keys can use, per chat; the list is grouped by provider, and a chat can go on with another provider's model. Chats, including the query results the model saw, are saved unencrypted in dbpad's local SQLite file until you delete them.

Questions and query results go to the provider of the chosen model, which bills your account there. Switching a chat to another provider sends it the earlier questions and results too. Claude Opus 5.6 requires Anthropic to retain data for 30 days; other models can differ. OpenAI is asked not to store chats, but keeps abuse-monitoring logs for up to 30 days.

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
| `cmd/dbpad-mcp`, `internal/aitools`                                            | the MCP server and what AI tools may do                               |
| `internal/aichat`                                                              | the chat and its providers                                            |
| `internal/source/{pg,ch,redis,s3files}`                                        | Postgres, ClickHouse, Redis and S3 modules                            |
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
