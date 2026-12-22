import { describe, expect, it } from "vitest";
import {
  DEFAULT_FORMAT_SETTINGS, formatSqlText, mapOffsetByNonWhitespace, type FormatDialect, type FormatOutcome,
  type FormatSettings, type LayoutFunction,
} from "./formatSql";
import { compareTokenStreams, lexSql } from "./sqlTokens";

function formatted(sqlText: string, dialect: FormatDialect, settings: FormatSettings = DEFAULT_FORMAT_SETTINGS): string {
  const outcome: FormatOutcome = formatSqlText(sqlText, dialect, settings);
  if (!outcome.ok) throw new Error(outcome.reason);
  return outcome.text;
}

describe("postgres preservation", () => {
  it("keeps :name parameters and ::casts", () => {
    const result = formatted("select a::int, :user_id, b::text from t where x = :user_id and y=:other", "postgresql");
    expect(result).toContain(":user_id");
    expect(result).toContain(":other");
    expect(result).toContain("a::int");
    expect(result).toContain("b::text");
    expect(result).toContain("SELECT");
  });

  it("keeps $1 positional parameters", () => {
    const result = formatted("select * from t where a = $1 and b = $2 and c=$10", "postgresql");
    expect(result).toMatch(/\$1\b/);
    expect(result).toMatch(/\$2\b/);
    expect(result).toMatch(/\$10\b/);
  });

  it("does not touch dollar-quoted bodies, tagged or not", () => {
    const body = "begin\n  select   1 ;\n    return   new;\nend";
    const input = `create function f() returns trigger as $$${body}$$ language plpgsql; create function g() returns int as $fn$  select   2  $fn$ language sql;`;
    const result = formatted(input, "postgresql");
    expect(result).toContain(`$$${body}$$`);
    expect(result).toContain("$fn$  select   2  $fn$");
    expect(result).toContain("CREATE");
  });

  it("keeps string literals, quoted identifiers and comments", () => {
    const input = "select 'It''s   here', E'a\\'b', \"Mixed Case\" , 1 -- trailing comment  \nfrom t /* block\n   comment */ where x = 'select from where'";
    const result = formatted(input, "postgresql");
    expect(result).toContain("'It''s   here'");
    expect(result).toContain("E'a\\'b'");
    expect(result).toContain('"Mixed Case"');
    expect(result).toContain("-- trailing comment");
    expect(result).toContain("'select from where'");
    expect(result).toMatch(/\/\* block\s+comment \*\//);
  });

  it("keeps JSON operators", () => {
    const result = formatted("select data->'a'->>'b', data#>'{a,b}', data@>'{\"x\":1}', data#>>'{c}' from t where tags @> array['x']", "postgresql");
    for (const operator of ["->", "->>", "#>", "@>", "#>>"]) expect(result).toContain(operator);
    expect(result).not.toMatch(/- >|# >|@ >/);
  });

  it("keeps identifier case and does not change meaning when keywords go lower", () => {
    const result = formatted("SELECT UserId FROM Orders WHERE Status = 'X'", "postgresql", { ...DEFAULT_FORMAT_SETTINGS, keywordCase: "lower" });
    expect(result).toContain("select");
    expect(result).toContain("UserId");
    expect(result).toContain("Orders");
  });
});

describe("clickhouse preservation", () => {
  it("keeps {name:Type} parameters byte for byte", () => {
    const result = formatted("select * from events where id = {id:UInt64} and name = {name:String} and ts > {from:DateTime64(3)} and a={arr:Array(String)}", "clickhouse");
    for (const parameter of ["{id:UInt64}", "{name:String}", "{from:DateTime64(3)}", "{arr:Array(String)}"]) expect(result).toContain(parameter);
  });

  it("keeps SETTINGS, FORMAT, FINAL, PREWHERE, ARRAY JOIN and lambdas", () => {
    const input = "select arrayMap(x -> x + 1, arr) as incremented, toDate(ts) from events final array join tags as tag prewhere a = 1 where b = 2 order by ts limit 10 settings max_threads = 4, max_execution_time = 10 format JSONEachRow";
    const result = formatted(input, "clickhouse");
    expect(result).toMatch(/FINAL/);
    expect(result).toMatch(/PREWHERE/);
    expect(result).toMatch(/ARRAY JOIN/);
    expect(result).toMatch(/SETTINGS/);
    expect(result).toMatch(/FORMAT/);
    expect(result).toContain("arrayMap");
    expect(result).toContain("toDate");
    expect(result).toMatch(/x -> x \+ 1/);
    expect(result).toContain("max_threads");
    expect(result).toContain("JSONEachRow");
  });

  it("keeps camelCase functions, types and backtick identifiers", () => {
    const result = formatted("select toStartOfInterval(ts, INTERVAL 1 hour), CAST(x AS Nullable(UInt64)), `weird col` from db.t", "clickhouse");
    expect(result).toContain("toStartOfInterval");
    expect(result).toContain("Nullable(UInt64)");
    expect(result).toContain("`weird col`");
  });

  it("never changes the case of names that look like keywords (ClickHouse names are case-sensitive)", () => {
    const result = formatted("select events.tags, t.format, myCol, format, final, settings, `order` from events final array join tags as tag where events.name = 'x'", "clickhouse");
    expect(result).toContain("events.tags");
    expect(result).toContain("t.format");
    expect(result).toContain("myCol");
    expect(result).toContain("SELECT events.tags, t.format, myCol, format, final, settings, `order`");
    expect(result).toContain("FROM events FINAL");
    expect(result).toContain("ARRAY JOIN tags AS tag");
    expect(formatted("select format from t", "clickhouse")).toBe("SELECT format\nFROM t");
  });

  it("keeps strings with backslash escapes and comments", () => {
    const result = formatted("select 'a\\'b', 'x' -- c\nfrom t", "clickhouse");
    expect(result).toContain("'a\\'b'");
    expect(result).toContain("-- c");
  });
});

describe("safety check", () => {
  const brokenLayouts: Record<string, LayoutFunction> = {
    "drops a token": (sqlText) => sqlText.replace("where", ""),
    "changes a literal": (sqlText) => sqlText.replace("'a'", "'b'"),
    "splits a JSON operator": (sqlText) => sqlText.replace("->>", "- >>"),
    "changes a parameter": (sqlText) => sqlText.replace(":p", ":q"),
    "adds a statement": (sqlText) => `${sqlText}; select 1`,
    "drops a comment": (sqlText) => sqlText.replace(/--.*$/m, ""),
    "returns nothing": () => "",
  };
  for (const [description, brokenLayout] of Object.entries(brokenLayouts)) {
    it(`refuses a layout that ${description}`, () => {
      const outcome = formatSqlText("select a->>'k' from t where x = 'a' and y = :p -- note\n", "postgresql", DEFAULT_FORMAT_SETTINGS, brokenLayout);
      expect(outcome.ok).toBe(false);
      if (!outcome.ok) expect(outcome.reason).toMatch(/^Not formatted/);
    });
  }

  it("accepts whitespace and keyword-case-only differences", () => {
    const outcome = formatSqlText("select a from t", "postgresql", DEFAULT_FORMAT_SETTINGS, () => "SELECT\n  a\nFROM\n  t");
    expect(outcome.ok).toBe(true);
  });

  it("refuses when a dollar-quoted body is altered", () => {
    const outcome = formatSqlText("do $$ select 1 $$", "postgresql", DEFAULT_FORMAT_SETTINGS, (sqlText) => sqlText.replace("select 1", "select  1"));
    expect(outcome.ok).toBe(false);
  });

  it("refuses when a ClickHouse parameter is altered", () => {
    const outcome = formatSqlText("select {id:UInt64}", "clickhouse", DEFAULT_FORMAT_SETTINGS, (sqlText) => sqlText.replace("{id:UInt64}", "{id: UInt64}"));
    expect(outcome.ok).toBe(false);
  });

  it("reports a layout that throws", () => {
    const outcome = formatSqlText("select 1", "postgresql", DEFAULT_FORMAT_SETTINGS, () => { throw new Error("boom\nsecond line"); });
    expect(outcome).toEqual({ ok: false, reason: "Not formatted: boom" });
  });

  it("refuses unterminated input without calling the layout", () => {
    const outcome = formatSqlText("select 'abc", "postgresql", DEFAULT_FORMAT_SETTINGS, () => { throw new Error("must not run"); });
    expect(outcome).toEqual({ ok: false, reason: "Not formatted: unterminated string literal" });
  });

  it("tokenizer comparison ignores whitespace/case but not content", () => {
    const tokensOf = (sqlText: string) => lexSql(sqlText, "postgresql").tokens;
    expect(compareTokenStreams(tokensOf("select  a::int"), tokensOf("SELECT\n a::int")).equal).toBe(true);
    expect(compareTokenStreams(tokensOf("select a::int"), tokensOf("select a: :int")).equal).toBe(false);
    expect(compareTokenStreams(tokensOf("select $1"), tokensOf("select $ 1")).equal).toBe(false);
    expect(compareTokenStreams(tokensOf("select 'A'"), tokensOf("select 'a'")).equal).toBe(false);
    expect(compareTokenStreams(tokensOf('select "A"'), tokensOf('select "a"')).equal).toBe(false);
  });
});

describe("settings", () => {
  const input = "select a, b from t where x = 1";
  it("upper / lower / preserve keyword case", () => {
    expect(formatted(input, "postgresql")).toContain("SELECT");
    expect(formatted(input, "postgresql", { ...DEFAULT_FORMAT_SETTINGS, keywordCase: "lower" })).toContain("select a, b\nfrom t\nwhere x = 1");
    expect(formatted("SELECT a from t Where x = 1", "postgresql", { ...DEFAULT_FORMAT_SETTINGS, keywordCase: "preserve" })).toBe("SELECT a\nfrom t\nWhere x = 1");
  });
  it("indent of 2, 4 spaces and tab (ALTER actions, CREATE TABLE columns)", () => {
    const alter = "alter table t add column a int, drop column b";
    expect(formatted(alter, "postgresql")).toContain("\n    ADD COLUMN a int");
    expect(formatted(alter, "postgresql", { ...DEFAULT_FORMAT_SETTINGS, indent: "2" })).toContain("\n  ADD COLUMN a int");
    expect(formatted(alter, "postgresql", { ...DEFAULT_FORMAT_SETTINGS, indent: "tab" })).toContain("\n\tADD COLUMN a int");
    expect(DEFAULT_FORMAT_SETTINGS.indent).toBe("4");
  });
  it("lines between statements: kept as typed, never fewer than the setting", () => {
    const twoStatements = "select 1; select 2;";
    expect(formatted(twoStatements, "postgresql")).toBe("SELECT 1;\nSELECT 2;");
    expect(formatted(twoStatements, "postgresql", { ...DEFAULT_FORMAT_SETTINGS, linesBetweenStatements: 1 })).toBe("SELECT 1;\n\nSELECT 2;");
    expect(formatted(twoStatements, "postgresql", { ...DEFAULT_FORMAT_SETTINGS, linesBetweenStatements: 2 })).toBe("SELECT 1;\n\n\nSELECT 2;");
    expect(formatted("select 1;\n\nselect 2;", "postgresql")).toBe("SELECT 1;\n\nSELECT 2;");
  });
});

describe("multi-statement, empty and whitespace", () => {
  it("formats several statements and keeps their order", () => {
    const result = formatted("select 1;\nupdate t set a=1 where b=2;\ndelete from t where c=3;", "postgresql");
    expect(result.indexOf("SELECT")).toBeLessThan(result.indexOf("UPDATE"));
    expect(result.indexOf("UPDATE")).toBeLessThan(result.indexOf("DELETE"));
    expect(result.match(/;/g)).toHaveLength(3);
  });
  it("refuses empty and whitespace-only text", () => {
    expect(formatSqlText("", "postgresql", DEFAULT_FORMAT_SETTINGS)).toEqual({ ok: false, reason: "Nothing to format" });
    expect(formatSqlText("  \n\t ", "clickhouse", DEFAULT_FORMAT_SETTINGS)).toEqual({ ok: false, reason: "Nothing to format" });
  });
  it("preserves leading and trailing whitespace of the region", () => {
    expect(formatted("  \nselect 1  \n", "postgresql")).toBe("  \nSELECT 1  \n");
  });
  it("lays out the user's ClickHouse ALTER like DataGrip", () => {
    expect(formatted(
      "alter table example.product_keyword_tracking_stream_local add column if not exists rating String after input_longitude, add column if not exists rating_count String after rating;",
      "clickhouse",
    )).toBe([
      "ALTER TABLE example.product_keyword_tracking_stream_local",
      "    ADD COLUMN IF NOT EXISTS rating       String AFTER input_longitude,",
      "    ADD COLUMN IF NOT EXISTS rating_count String AFTER rating;",
    ].join("\n"));
  });
  it("unrecognised statements only get whitespace and leading-keyword normalisation", () => {
    expect(formatted("drop   table if exists   Foo_Bar  cascade", "postgresql")).toBe("DROP TABLE IF EXISTS Foo_Bar CASCADE");
    expect(formatted("vacuum   (analyze)   MyTable", "postgresql")).toBe("VACUUM (analyze) MyTable");
  });
  it("keeps a line comment before the semicolon from swallowing it", () => {
    const result = formatted("select 1 -- one\n;", "postgresql");
    expect(result).toBe("SELECT 1 -- one\n;");
  });
});

describe("cursor mapping", () => {
  it("keeps the cursor at the same token", () => {
    const original = "select a, b from t";
    const formattedText = "SELECT\n  a,\n  b\nFROM\n  t";
    const offsetBeforeB = original.indexOf("b");
    const mapped = mapOffsetByNonWhitespace(original, formattedText, offsetBeforeB);
    expect(formattedText.slice(mapped).trimStart()).toMatch(/^b/);
    expect(mapOffsetByNonWhitespace(original, formattedText, 0)).toBe(0);
    expect(mapOffsetByNonWhitespace(original, formattedText, original.length)).toBe(formattedText.length);
  });
});

describe("large input", () => {
  it("formats a 5,000-line query in under 300 ms", () => {
    const columns = Array.from({ length: 5000 }, (_unused, columnNumber) => `  col_${columnNumber} + ${columnNumber} as c${columnNumber}`);
    const input = `select\n${columns.join(",\n")}\nfrom big where a = :p and b::int = 1`;
    formatSqlText(input, "postgresql", DEFAULT_FORMAT_SETTINGS); // warm-up
    const startedAt = performance.now();
    const outcome = formatSqlText(input, "postgresql", DEFAULT_FORMAT_SETTINGS);
    const elapsedMs = performance.now() - startedAt;
    console.log(`5000-line query formatted in ${elapsedMs.toFixed(0)} ms (ok=${outcome.ok})`);
    expect(outcome.ok).toBe(true);
    expect(elapsedMs).toBeLessThan(300);
  });
});
