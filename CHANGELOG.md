# Changelog

What changed for people who use dbpad, newest version first. Add a line under "Unreleased" with each change; when `VERSION` goes up, that list becomes the section of the new version. The build scripts stop when the version in `VERSION` has no section here.

## Unreleased

### Added

- Table/object search now matches multi-word queries fuzzily: each word just has to appear in the name, in order, so a shorthand like "insta campaign details" still finds `instamart_ad_campaign_details`.
- Recent searches per connection, shown when the search box is empty; saved once you pause typing for a few seconds, capped at 3.
- Export data has a "Copy result" tab that puts the loaded rows on the clipboard in the chosen format (CSV, TSV, JSON, SQL, Markdown ...) instead of saving a file.

## 1.4.0 - 2027-01-02

### Added

- Test connection also tries the read-only user of AI access, and says whether it can only read.
- The chat finds Claude Code in more places: installed with npm (on Windows too), nvm, pnpm, Volta, Bun and others. If it still can't be found, you can enter its path.

### Changed

- The command that adds dbpad to Claude Code makes it available in all your projects.

## 1.3.0 - 2027-01-02

### Added

- Turning on AI access with a read-only user on Postgres, ClickHouse or Redis asks the server what that user may change, and warns you when it can write. For S3 keys the form says that dbpad can't check them.

### Changed

- AI tools can read only the passwords AI access needs: the read-only user's, or the connection's own where you chose the same user.

## 1.2.0 - 2027-01-02

### Added

- Chat: type `#` and part of a table's name to pick the table from a list, or leave the partial name for the AI to match.
- The window opens maximised.

### Changed

- Claude Code is the first provider in the chat's list, and answers a first chat when it is turned on.
- The chat icon stays in the corner of the window when the panel opens.

## 1.1.0 - 2027-01-01

### Added

- Chat: ask questions in plain language. A model finds the tables, keys and files, reads them across the connections you opened to AI, and shows every statement. It uses the Claude Code installed on your computer, or your own Anthropic or OpenAI API key.
- AI access, per connection and off by default: `dbpad-mcp` lets Claude Code and other MCP clients read the Postgres, ClickHouse, Redis and S3 connections you choose. It cannot change data, and production connections need a read-only user.
- AI tools can search the query history of the connections you opened to AI. Statements that may hold a password or key are left out.

## 1.0.0 - 2026-12-30

The first version: a native macOS client for Postgres, ClickHouse, Redis and files on S3.

- SQL consoles saved as files, with table and column name suggestions, a formatter, query plans, and runs of many statements with a report.
- Object explorer with fast search, for servers with very many tables.
- Table tabs with filters and sorting, and a result grid for large results.
- Row editing and foreign-key navigation on Postgres.
- Postgres dump import and export, and result export as CSV, TSV, JSON, JSONL, SQL or Markdown.
- Redis key browser, key editing and console.
- Read-only S3 browser: open and query Parquet, CSV, TSV and JSON files.
- Guards for production connections: read-only by default, with typed confirmations.
- Light and dark themes.
- An untested Windows 10/11 (x64) build from source.
