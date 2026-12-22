# Formatter golden files

`postgres/` and `clickhouse/` hold `NN-name.in.sql` (lower-case, usually one line) and `NN-name.out.sql`
(what DataGrip's own command-line formatter produced). `../golden.test.ts` requires an exact match.

- **DataGrip version:** 2026.1.3, build DB-261.24374.56.
- **Code style:** the user's own scheme (`~/Library/Application Support/JetBrains/DataGrip2026.1/codestyles/Default.xml`) is empty,
  so DataGrip's defaults apply. The only override is `KEYWORD_CASE = 2` (upper), in `datagrip-code-style.xml`: with defaults alone
  DataGrip leaves keyword case as typed, while the user's screenshot shows upper-case keywords. Running the whole corpus with
  `-allowDefaults` and no `-s` gives identical output apart from letter case. `version="6"` on `SqlCodeStyleSettings` matters: without it
  DataGrip migrates the settings and drops the indent.
- **Corpus:** 68 Postgres + 71 ClickHouse statements. Files 01-48 are the first corpus; 50-72 were written afterwards,
  after the layout rules existed, as a held-out check (46 of 46 matched after small fixes).

## Recipe (headless, isolated from a running DataGrip)

1. Properties file with `idea.config.path`, `idea.system.path`, `idea.log.path`, `idea.plugins.path` pointing at scratch folders;
   `export DATAGRIP_PROPERTIES=<that file>` (never run without it: DataGrip falls back to the real config directory).
2. The CLI formats in a temporary default project, so `.idea/sqldialects.xml` is ignored. The dialect comes from the default project:
   `<config>/options/project.default.xml` with
   `<component name="SqlDialectMappings"><file url="PROJECT" dialect="PostgreSQL|ClickHouse"/></component>`
   inside `ProjectManager/defaultProject`.
3. `~/Applications/DataGrip.app/Contents/bin/format.sh -s datagrip-code-style.xml -allowDefaults <files>` (files are rewritten in place).

## Known deviations (6, all ClickHouse)

DataGrip's ClickHouse dialect does not parse these, so its output is one keyword per line or a clause glued to the FROM line.
dbpad lays them out sanely instead; the test only checks them for safety (same tokens) and idempotency.

- `28-alter-update`, `29-alter-delete`: DataGrip prints `ALTER` / `TABLE` / `events` on separate lines. dbpad: `ALTER TABLE events` + indented `UPDATE …` / `WHERE …`.
- `37-format`: `FORMAT` and its argument on separate lines. dbpad: `FORMAT JSONEachRow`.
- `38-settings`, `39-settings-after-order`, `40-final-sample-settings`: `SETTINGS` glued to FROM, or its first setting on a separate line. dbpad: `SETTINGS a = 1, b = 2` on its own line.

## Dollar-quoted bodies

DataGrip re-indents PL/pgSQL bodies (`26-create-function`, `27-function-tagged`). dbpad keeps `$$…$$` bodies byte-identical, so the test
substitutes the input's body into the expected text before comparing (everything outside the body must match exactly).

## DataGrip quirks that are copied on purpose

`ANY` / `ASOF` stay on the FROM line before the join, `PREWHERE` / `SAMPLE` / `FINAL` stay on the FROM line, `DELETE` is alone on its line
before `FROM`, a leading `PRIMARY KEY` overflows the aligned type column, a select list the user already broke after a comma stays one item per line,
and a ClickHouse lambda (`x -> …`) in a select list forces one item per line.
