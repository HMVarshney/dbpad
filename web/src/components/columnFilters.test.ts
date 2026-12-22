import { describe, expect, it } from "vitest";
import {
  buildColumnTerm, buildValuesSql, buildWrappedQuery, COMPARISON_OPERATORS, escapeLikePattern, quoteIdentifier,
  type ColumnCondition, type SqlDialect,
} from "./columnFilters";
import { cellValueText } from "./sqlLiterals";
import { checkedValueKeys, hasColumnTerm, replaceColumnTerms, splitWhereTerms } from "./whereTerms";

function termOf(columnName: string, columnType: string, condition: ColumnCondition, dialect: SqlDialect): string {
  return buildColumnTerm(columnName, columnType, condition, dialect);
}

describe("identifier quoting", () => {
  it("doubles double quotes for Postgres", () => {
    expect(quoteIdentifier('we"ird', "postgres")).toBe('"we""ird"');
  });
  it("escapes backtick and backslash for ClickHouse", () => {
    expect(quoteIdentifier("we`ird\\x", "clickhouse")).toBe("`we\\`ird\\\\x`");
  });
});

describe("LIKE escaping and cell text", () => {
  it("escapes backslash, percent and underscore", () => {
    expect(escapeLikePattern("50%_off\\")).toBe("50\\%\\_off\\\\");
  });
  it("renders scalars as text and objects as JSON", () => {
    expect(cellValueText(5)).toBe("5");
    expect(cellValueText(true)).toBe("true");
    expect(cellValueText("a")).toBe("a");
    expect(cellValueText({ a: [1] })).toBe('{"a":[1]}');
    expect(cellValueText([1, 2])).toBe("[1,2]");
  });
});

describe("Postgres terms", () => {
  it.each([
    ["=", `"name" = 'x'`],
    ["!=", `"name" <> 'x'`],
    ["<", `"name" < 'x'`],
    [">", `"name" > 'x'`],
    ["<=", `"name" <= 'x'`],
    [">=", `"name" >= 'x'`],
  ] as const)("operator %s", (operator, expectedTerm) => {
    expect(termOf("name", "text", { operator, value: "x" }, "postgres")).toBe(expectedTerm);
  });
  it("writes numbers bare for numeric columns and quotes them otherwise", () => {
    expect(termOf("id", "int8", { operator: ">", value: "5" }, "postgres")).toBe(`"id" > 5`);
    expect(termOf("id", "text", { operator: ">", value: "5" }, "postgres")).toBe(`"id" > '5'`);
    expect(termOf("id", "int8", { operator: "=", value: "5 OR 1=1" }, "postgres")).toBe(`"id" = '5 OR 1=1'`);
  });
  it("quotes values with quotes and injection text", () => {
    expect(termOf("name", "text", { operator: "=", value: "it's" }, "postgres")).toBe(`"name" = 'it''s'`);
    expect(termOf("name", "text", { operator: "=", value: "'); DROP TABLE x; --" }, "postgres")).toBe(`"name" = '''); DROP TABLE x; --'`);
  });
  it("contains escapes LIKE characters and is case-insensitive", () => {
    expect(termOf("name", "text", { operator: "contains", value: "a%b_c\\" }, "postgres")).toBe(`"name"::text ILIKE '%a\\%b\\_c\\\\%'`);
    expect(termOf("name", "text", { operator: "contains", value: "it's" }, "postgres")).toBe(`"name"::text ILIKE '%it''s%'`);
  });
  it("starts with", () => {
    expect(termOf("name", "text", { operator: "startsWith", value: "ab%" }, "postgres")).toBe(`"name"::text ILIKE 'ab\\%%'`);
  });
  it("NULL operators", () => {
    expect(termOf("n", "text", { operator: "isNull" }, "postgres")).toBe(`"n" IS NULL`);
    expect(termOf("n", "text", { operator: "isNotNull" }, "postgres")).toBe(`"n" IS NOT NULL`);
  });
  it("IN, IN with NULL, NULL only, nothing", () => {
    expect(termOf("n", "int4", { operator: "in", values: ["1", "2"], includeNull: false }, "postgres")).toBe(`"n" IN (1, 2)`);
    expect(termOf("n", "int4", { operator: "in", values: ["1"], includeNull: true }, "postgres")).toBe(`("n" = 1 OR "n" IS NULL)`);
    expect(termOf("n", "int4", { operator: "in", values: [], includeNull: true }, "postgres")).toBe(`"n" IS NULL`);
    expect(termOf("n", "int4", { operator: "in", values: [], includeNull: false }, "postgres")).toBe("");
    expect(termOf("s", "text", { operator: "in", values: ["a", "", "it's"], includeNull: false }, "postgres")).toBe(`"s" IN ('a', '', 'it''s')`);
  });
  it("quotes odd column names", () => {
    expect(termOf('a"b', "text", { operator: "=", value: "1" }, "postgres")).toBe(`"a""b" = '1'`);
  });
});

describe("ClickHouse terms", () => {
  it("writes numbers bare for numeric columns", () => {
    expect(termOf("n", "UInt64", { operator: ">=", value: "5" }, "clickhouse")).toBe("`n` >= 5");
    expect(termOf("n", "Nullable(UInt64)", { operator: ">=", value: "18446744073709551615" }, "clickhouse")).toBe("`n` >= 18446744073709551615");
  });
  it.each([
    ["=", "="], ["!=", "<>"], ["<", "<"], [">", ">"], ["<=", "<="],
  ] as const)("operator %s", (operator, sqlOperator) => {
    expect(termOf("t", "DateTime('UTC')", { operator, value: "2026-01-01 00:00:00" }, "clickhouse")).toBe(`\`t\` ${sqlOperator} '2026-01-01 00:00:00'`);
  });
  it("contains is case-insensitive, starts with is case-sensitive (as before)", () => {
    expect(termOf("s", "String", { operator: "contains", value: "a%b" }, "clickhouse")).toBe("toString(`s`) ILIKE '%a\\\\%b%'");
    expect(termOf("s", "String", { operator: "startsWith", value: "ab" }, "clickhouse")).toBe("toString(`s`) LIKE 'ab%'");
  });
  it("escapes quotes and backslashes", () => {
    expect(termOf("s", "String", { operator: "=", value: "it's \\ \\'" }, "clickhouse")).toBe("`s` = 'it\\'s \\\\ \\\\\\''");
    expect(termOf("s", "String", { operator: "=", value: "'); DROP TABLE x; --" }, "clickhouse")).toBe("`s` = '\\'); DROP TABLE x; --'");
  });
  it("IN with and without NULL", () => {
    expect(termOf("n", "Nullable(UInt64)", { operator: "in", values: ["1", "2"], includeNull: true }, "clickhouse"))
      .toBe("(`n` IN (1, 2) OR `n` IS NULL)");
    expect(termOf("s", "String", { operator: "in", values: ["a'b"], includeNull: false }, "clickhouse")).toBe("`s` = 'a\\'b'");
  });
  it("renders Map, Array and Tuple values as inline literals", () => {
    expect(termOf("m", "Map(String, UInt64)", { operator: "=", value: '{"k":0}' }, "clickhouse")).toBe("`m` = {'k':0}");
    expect(termOf("m", "Map(String, String)", { operator: "=", value: `{"it's":"q\\"uote"}` }, "clickhouse")).toBe("`m` = {'it\\'s':'q\"uote'}");
    expect(termOf("a", "Array(String)", { operator: "in", values: ['["x\'y"]', '["z"]'], includeNull: false }, "clickhouse"))
      .toBe("`a` IN (['x\\'y'], ['z'])");
    expect(termOf("t", "Tuple(UInt8, String)", { operator: "=", value: '[1,"a"]' }, "clickhouse")).toBe("`t` = (1,'a')");
  });
  it("quotes backticks in names", () => {
    expect(termOf("a`b", "String", { operator: "=", value: "1" }, "clickhouse")).toBe("`a\\`b` = '1'");
  });
});

describe("terms read back by the WHERE text editor", () => {
  const conditions: ColumnCondition[] = [
    ...COMPARISON_OPERATORS.map(({ operator }) => ({ operator, value: "it's 5" }) as ColumnCondition),
    { operator: "isNull" }, { operator: "isNotNull" },
    { operator: "in", values: ["a", "b"], includeNull: false },
    { operator: "in", values: ["a"], includeNull: true },
    { operator: "in", values: [], includeNull: true },
  ];
  for (const dialect of ["postgres", "clickhouse"] as const) {
    it.each(conditions)(`${dialect}: %j is recognised as a term about its column and replaced by the next one`, (condition) => {
      const term = termOf("Mixed Case", "text", condition, dialect);
      expect(hasColumnTerm(splitWhereTerms(term, dialect), "mixed case", dialect)).toBe(true);
      expect(hasColumnTerm(splitWhereTerms(term, dialect), "other", dialect)).toBe(false);
      const where = `a = 1 AND ${term} AND b = 2`;
      expect(replaceColumnTerms(where, "Mixed Case", null, dialect)).toBe("a = 1 AND b = 2");
      expect(replaceColumnTerms(where, "Mixed Case", `"Mixed Case" IS NULL`, dialect)).toBe(`a = 1 AND b = 2 AND "Mixed Case" IS NULL`);
    });
  }
  it.each(["postgres", "clickhouse"] as const)("%s: a value list pre-checks exactly the values it was written from", (dialect) => {
    const values = ["plain", "it's", "back\\slash", "", "line\nbreak", "'); DROP TABLE x; --", "naïve 日本"];
    const term = termOf("s", "text", { operator: "in", values, includeNull: true }, dialect);
    expect(term).not.toMatch(/\n/);
    const keys = checkedValueKeys(splitWhereTerms(term, dialect), "s", dialect);
    expect(keys?.filter((key) => key !== "\u0000null")).toEqual(values);
    expect(keys).toContain("\u0000null");
  });
  it.each(["postgres", "clickhouse"] as const)("%s: one ticked value is written with = and pre-checks again", (dialect) => {
    for (const includeNull of [false, true]) {
      const term = termOf("s", "text", { operator: "in", values: ["it's"], includeNull }, dialect);
      expect(term).toContain(" = ");
      const keys = checkedValueKeys(splitWhereTerms(term, dialect), "s", dialect);
      expect(keys?.filter((key) => key !== "\u0000null")).toEqual(["it's"]);
      expect(replaceColumnTerms(`x = 1 AND ${term}`, "s", null, dialect)).toBe("x = 1");
    }
  });
});

describe("wrapped query", () => {
  const original = "select * from t;";

  it("returns the original statement untouched when nothing is applied", () => {
    expect(buildWrappedQuery(original, [], "  ")).toBe(original);
  });
  it("wraps the free-text WHERE as typed", () => {
    expect(buildWrappedQuery(original, [], "id > 3")).toBe("SELECT * FROM (\nselect * from t\n) AS dbpad_result\nWHERE id > 3");
    expect(buildWrappedQuery(original, [], ' a = 1 OR "b" IN (1, 2) ')).toBe(
      "SELECT * FROM (\nselect * from t\n) AS dbpad_result\nWHERE a = 1 OR \"b\" IN (1, 2)",
    );
  });
  it("combines WHERE and ORDER BY", () => {
    expect(buildWrappedQuery(original, [{ columnIndex: 1, direction: "desc" }], "id > 3")).toBe([
      "SELECT * FROM (", "select * from t", ") AS dbpad_result", "WHERE id > 3", "ORDER BY 2 DESC",
    ].join("\n"));
  });
  it("keeps a trailing comment of the statement from swallowing the closing paren", () => {
    expect(buildWrappedQuery("select 1 -- c", [], "`n` = 1")).toBe("SELECT * FROM (\nselect 1 -- c\n) AS dbpad_result\nWHERE `n` = 1");
  });
  it("sort only", () => {
    expect(buildWrappedQuery(original, [{ columnIndex: 0, direction: "asc" }], ""))
      .toBe("SELECT * FROM (\nselect * from t\n) AS dbpad_result\nORDER BY 1 ASC");
  });
});

describe("values query", () => {
  it("groups the original statement by the column", () => {
    expect(buildValuesSql("select * from t;", 'a"b', "postgres")).toBe(
      'SELECT "a""b" AS value, count(*) AS rows FROM (\nselect * from t\n) AS dbpad_values GROUP BY 1 ORDER BY 2 DESC LIMIT 100',
    );
    expect(buildValuesSql("select 1", "n", "clickhouse")).toContain("SELECT `n` AS value");
  });
  it("narrows by the other columns' filters, never by the column's own", () => {
    const whereText = `status = 'ACTIVE' AND "platform" = 'ANDROID'`;
    const otherFilters = replaceColumnTerms(whereText, "platform", null, "postgres");
    expect(buildValuesSql("select * from t", "platform", "postgres", otherFilters)).toBe(
      'SELECT "platform" AS value, count(*) AS rows FROM (\nSELECT * FROM (\nselect * from t\n) AS dbpad_result\nWHERE status = \'ACTIVE\'\n) AS dbpad_values GROUP BY 1 ORDER BY 2 DESC LIMIT 100',
    );
    // a trailing line comment ends before the closing parenthesis
    expect(buildValuesSql("select * from t", "a", "postgres", "b = 1 -- note")).toContain("WHERE b = 1 -- note\n) AS dbpad_values");
    expect(buildValuesSql("select * from t", "a", "postgres", "   ")).toContain("select * from t\n) AS dbpad_values GROUP BY 1");
  });
});
