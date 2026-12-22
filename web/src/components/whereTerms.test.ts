import { describe, expect, it } from "vitest";
import {
  appendWhereTerm, checkedValueKeys, hasColumnTerm, NULL_VALUE_KEY, replaceColumnTerms, splitWhereTerms,
} from "./whereTerms";

const termTexts = (whereText: string, dialect: "postgres" | "clickhouse" = "postgres") => splitWhereTerms(whereText, dialect).map((term) => term.text);

describe("splitWhereTerms", () => {
  it("splits on top-level AND, any case, keeping each term as typed", () => {
    expect(termTexts("a = 1 and  b=2\nAND c   LIKE 'x'")).toEqual(["a = 1", "b=2", "c   LIKE 'x'"]);
  });
  it("is empty for blank text and one term for a single term", () => {
    expect(termTexts("   ")).toEqual([]);
    expect(termTexts(" a = 1 ")).toEqual(["a = 1"]);
  });
  it("does not split inside parentheses", () => {
    expect(termTexts("(a = 1 AND b = 2) AND c IN (SELECT x FROM t WHERE y AND z)")).toEqual(["(a = 1 AND b = 2)", "c IN (SELECT x FROM t WHERE y AND z)"]);
  });
  it("does not split inside strings or quoted names", () => {
    expect(termTexts(`a = 'x AND y' AND "b AND c" = 1 AND d = 'it''s AND'`)).toEqual([`a = 'x AND y'`, `"b AND c" = 1`, `d = 'it''s AND'`]);
    expect(termTexts("a = 'x AND y' AND `b AND c` = 1", "clickhouse")).toEqual(["a = 'x AND y'", "`b AND c` = 1"]);
  });
  it("reads backslashes as escapes only where the dialect does", () => {
    // Postgres standard string: the backslash is literal, so the quote ends the string and the AND is real
    expect(termTexts("a = 'x\\' AND b = 1")).toEqual(["a = 'x\\'", "b = 1"]);
    // ClickHouse: \' is an escaped quote, the string runs on
    expect(termTexts("a = 'x\\' AND b = 1'", "clickhouse")).toEqual(["a = 'x\\' AND b = 1'"]);
    // Postgres E'' string: backslash escapes
    expect(termTexts("a = E'x\\' AND b = 1' AND c = 2")).toEqual(["a = E'x\\' AND b = 1'", "c = 2"]);
  });
  it("does not split inside dollar quotes or comments", () => {
    expect(termTexts("a = $$x AND y$$ AND b = $tag$ AND $tag$ AND c = 1")).toEqual(["a = $$x AND y$$", "b = $tag$ AND $tag$", "c = 1"]);
    expect(termTexts("a = 1 -- AND b = 2\nAND c = 3")).toEqual(["a = 1 -- AND b = 2", "c = 3"]);
    expect(termTexts("a = 1 /* AND /* nested */ AND */ AND c = 3")).toEqual(["a = 1 /* AND /* nested */ AND */", "c = 3"]);
  });
  it("does not split BETWEEN ... AND ... or CASE expressions", () => {
    expect(termTexts("a BETWEEN 1 AND 5 AND b = 2")).toEqual(["a BETWEEN 1 AND 5", "b = 2"]);
    expect(termTexts("CASE WHEN a AND b THEN 1 END = 1 AND c = 2")).toEqual(["CASE WHEN a AND b THEN 1 END = 1", "c = 2"]);
  });
  it("only splits at the word AND", () => {
    expect(termTexts("brand = 1 AND android = 2 AND x_and = 3")).toEqual(["brand = 1", "android = 2", "x_and = 3"]);
  });
  it("treats text with a top-level OR as one opaque term", () => {
    const terms = splitWhereTerms("a = 1 OR b = 2 AND c = 3", "postgres");
    expect(terms).toEqual([{ text: "a = 1 OR b = 2 AND c = 3", isOpaque: true, wrapInParentheses: true }]);
  });
  it("treats unbalanced text as one opaque term without parentheses", () => {
    for (const unbalanced of ["a = 'x AND b = 1", "(a = 1 AND b = 2", "a = 1) AND b = 2", "a = 1 /* AND b = 2", "a = $$x AND b"]) {
      expect(splitWhereTerms(unbalanced, "postgres")).toEqual([{ text: unbalanced, isOpaque: true, wrapInParentheses: false }]);
    }
  });
  it("keeps a dangling AND visible as an empty term", () => {
    expect(termTexts("a = 1 AND")).toEqual(["a = 1", ""]);
  });
});

describe("hasColumnTerm", () => {
  const about = (whereText: string, columnName: string, dialect: "postgres" | "clickhouse" = "postgres") => (
    hasColumnTerm(splitWhereTerms(whereText, dialect), columnName, dialect)
  );
  it.each([
    `id = 5`, `ID=5`, `"id" = 5`, `"ID" <> 5`, `id != 5`, `id < 5`, `id > 5`, `id <= 5`, `id >= 5`,
    `id IN (1, 2)`, `id in (1)`, `id NOT IN (1, 2)`, `id not  in (1)`, `id LIKE 'a%'`, `id ILIKE 'a%'`, `id NOT LIKE 'a%'`, `id NOT ILIKE 'a'`,
    `id IS NULL`, `id is  not null`, `"id"::text ILIKE '%a%'`, `id::text LIKE 'a'`, `(id IN (1) OR id IS NULL)`, `( "id" IN (1, 2)  OR "id" IS NULL )`,
    `((id = 1))`, `id=5`, `id<>5`, `id   =   5`,
  ])("%s is about id", (termText) => {
    expect(about(`x = 0 AND ${termText} AND y = 1`, "id")).toBe(true);
  });
  it("matches ClickHouse forms: backticks and toString()", () => {
    expect(about("`id` = 5", "id", "clickhouse")).toBe(true);
    expect(about("toString(`id`) ILIKE '%a%'", "id", "clickhouse")).toBe(true);
    expect(about("toString( id ) LIKE 'a%'", "id", "clickhouse")).toBe(true);
    expect(about("(`id` IN (1) OR `id` IS NULL)", "id", "clickhouse")).toBe(true);
    expect(about("`a\\`b` = 5", "a`b", "clickhouse")).toBe(true);
  });
  it("matches quoted names with escaped quotes", () => {
    expect(about(`"a""b" = 5`, 'a"b')).toBe(true);
  });
  it.each([
    `idx = 5`, `id_ = 5`, `t.id = 5`, `"t"."id" = 5`, `id2 IN (1)`, `lower(id) = 'a'`, `NOT id = 5`, `5 = id`, `(id = 1 OR other = 2)`,
    `id BETWEEN 1 AND 2`, `id + 1 = 5`, `id`, `(id = 1 AND other = 2)`, `ident = 5`, `"id x" = 5`, `id IS DISTINCT FROM 5`, `'id' = 5`, `id = 5 OR other = 2`,
  ])("%s is not about id", (termText) => {
    expect(about(`x = 0 AND ${termText}`, "id")).toBe(false);
  });
  it("is false for an opaque OR text even when it starts with the column", () => {
    expect(about("id = 5 OR other = 2", "id")).toBe(false);
  });
  it("sees the term after a comment on the previous line", () => {
    expect(about("x = 1 -- first\nAND id = 5", "id")).toBe(true);
  });
});

describe("replaceColumnTerms", () => {
  it("appends to existing text without touching it", () => {
    expect(replaceColumnTerms("status =  'open'  and note LIKE '%x%'", "id", `"id" = 5`, "postgres"))
      .toBe(`status =  'open'  and note LIKE '%x%' AND "id" = 5`);
  });
  it("sets the term when the text is empty", () => {
    expect(replaceColumnTerms("", "id", `"id" = 5`, "postgres")).toBe(`"id" = 5`);
    expect(replaceColumnTerms("  \n ", "id", `"id" = 5`, "postgres")).toBe(`"id" = 5`);
  });
  it("replaces the column's terms and keeps the others as typed", () => {
    expect(replaceColumnTerms(`a  =1 AND id IN (1,2) and b like 'x%' AND "ID" > 3`, "id", `"id" = 9`, "postgres"))
      .toBe(`a  =1 AND b like 'x%' AND "id" = 9`);
  });
  it("removes the column's terms when there is no new term (Clear)", () => {
    expect(replaceColumnTerms("a = 1 AND id = 5", "id", null, "postgres")).toBe("a = 1");
    expect(replaceColumnTerms("id = 5", "id", null, "postgres")).toBe("");
    expect(replaceColumnTerms("id = 5 AND (id IN (1) OR id IS NULL)", "id", null, "postgres")).toBe("");
  });
  it("Clear leaves text untouched when it has nothing about the column", () => {
    expect(replaceColumnTerms("  a = 1  ", "id", null, "postgres")).toBe("  a = 1  ");
  });
  it("replaces the parenthesized NULL form", () => {
    expect(replaceColumnTerms(`("id" IN (1) OR "id" IS NULL) AND a = 1`, "id", `"id" IS NOT NULL`, "postgres")).toBe(`a = 1 AND "id" IS NOT NULL`);
  });
  it("leaves terms of other columns alone, including prefixes, expressions and other qualified names", () => {
    const where = `idx = 1 AND t.id = 2 AND lower(id) = 'a' AND (id = 1 OR other = 2)`;
    expect(replaceColumnTerms(where, "id", `"id" = 5`, "postgres")).toBe(`${where} AND "id" = 5`);
  });
  it("keeps strings with AND, parentheses and comments intact", () => {
    expect(replaceColumnTerms(`a = 'x AND id = 1' AND id = 2 AND note = 'it''s (' AND b = $$ AND id = 3 $$`, "id", `"id" = 4`, "postgres"))
      .toBe(`a = 'x AND id = 1' AND note = 'it''s (' AND b = $$ AND id = 3 $$ AND "id" = 4`);
  });
  it("keeps BETWEEN terms whole", () => {
    expect(replaceColumnTerms("price BETWEEN 1 AND 5 AND id = 2", "id", `"id" = 3`, "postgres")).toBe(`price BETWEEN 1 AND 5 AND "id" = 3`);
  });
  it("does not wrap a text with a top-level OR when it only gets a term appended... it parenthesizes it", () => {
    expect(replaceColumnTerms("a = 1 OR b = 2", "id", `"id" = 5`, "postgres")).toBe(`(a = 1 OR b = 2) AND "id" = 5`);
  });
  it("never edits inside a top-level OR text (it is one opaque block)", () => {
    expect(replaceColumnTerms("id = 1 OR id = 2", "id", `"id" = 5`, "postgres")).toBe(`(id = 1 OR id = 2) AND "id" = 5`);
  });
  it("Clear leaves an OR text alone", () => {
    expect(replaceColumnTerms("id = 1 OR id = 2", "id", null, "postgres")).toBe("id = 1 OR id = 2");
  });
  it("appends to unbalanced text without parentheses", () => {
    expect(replaceColumnTerms("a = 'oops", "id", `"id" = 5`, "postgres")).toBe(`a = 'oops AND "id" = 5`);
  });
  it("drops a dangling AND when rebuilding", () => {
    expect(replaceColumnTerms("a = 1 AND id = 2 AND", "id", `"id" = 3`, "postgres")).toBe(`a = 1 AND "id" = 3`);
  });
  it("starts a new line after a term that ends in a line comment, so the AND is not commented out", () => {
    expect(replaceColumnTerms("a = 1 -- note", "id", `"id" = 5`, "postgres")).toBe(`a = 1 -- note\nAND "id" = 5`);
    expect(replaceColumnTerms("a = 1 -- note\nAND id = 2", "id", `"id" = 5`, "postgres")).toBe(`a = 1 -- note\nAND "id" = 5`);
  });
  it("is idempotent: applying the same condition twice gives the same text", () => {
    const once = replaceColumnTerms("a = 1", "id", `"id" IN (1, 2)`, "postgres");
    expect(replaceColumnTerms(once, "id", `"id" IN (1, 2)`, "postgres")).toBe(once);
  });
  it("works with ClickHouse quoting", () => {
    expect(replaceColumnTerms("`a` = 1 AND `id` = 2", "id", "`id` = 3", "clickhouse")).toBe("`a` = 1 AND `id` = 3");
  });
});

describe("appendWhereTerm", () => {
  it("ANDs after existing text, parenthesizing a top-level OR", () => {
    expect(appendWhereTerm("", "a = 1", "postgres")).toBe("a = 1");
    expect(appendWhereTerm(" x = 1 ", "a = 1", "postgres")).toBe("x = 1 AND a = 1");
    expect(appendWhereTerm("x = 1 OR y = 2", "a = 1", "postgres")).toBe("(x = 1 OR y = 2) AND a = 1");
  });
});

describe("checkedValueKeys", () => {
  const keysOf = (whereText: string, columnName = "c", dialect: "postgres" | "clickhouse" = "postgres") => (
    checkedValueKeys(splitWhereTerms(whereText, dialect), columnName, dialect)
  );
  it("reads = and IN lists", () => {
    expect(keysOf(`"c" = 'a'`)).toEqual(["a"]);
    expect(keysOf(`"c" = 5`)).toEqual(["5"]);
    expect(keysOf(`"c" = -5.5e3`)).toEqual(["-5.5e3"]);
    expect(keysOf(`c = true`)).toEqual(["true"]);
    expect(keysOf(`"c" IN ('a', 'b''c', '', 7)`)).toEqual(["a", "b'c", "", "7"]);
    expect(keysOf(`"c"::text IN ('a')`)).toEqual(["a"]);
  });
  it("reads the NULL forms", () => {
    expect(keysOf(`"c" IS NULL`)).toEqual([NULL_VALUE_KEY]);
    expect(keysOf(`("c" IN ('a', 'b') OR "c" IS NULL)`)).toEqual(["a", "b", NULL_VALUE_KEY]);
  });
  it("reads dialect string escapes", () => {
    expect(keysOf(`"c" = 'a\\b'`)).toEqual(["a\\b"]);
    expect(keysOf("`c` = 'it\\'s \\\\ x'", "c", "clickhouse")).toEqual(["it's \\ x"]);
    expect(keysOf(`"c" = E'l1\\nl2'`)).toEqual(["l1\nl2"]);
    expect(keysOf("`c` IN ('l1\\nl2')", "c", "clickhouse")).toEqual(["l1\nl2"]);
  });
  it("ignores other columns' terms", () => {
    expect(keysOf(`a = 1 AND "c" IN ('x') AND b = 2`)).toEqual(["x"]);
  });
  it.each([
    `c > 5`, `c <> 5`, `c LIKE 'a%'`, `c::text ILIKE '%a%'`, `c IS NOT NULL`, `c NOT IN (1)`, `c IN (SELECT 1)`, `c IN (1, now())`, `c = now()`,
    `c = 'a' || 'b'`, `c = 1 + 2`, `c IN ()`, `c IN (1,)`, `c IN (1 2)`, `c = 'a' 'b'`, `c = {'a':1}`, `c = 5abc`, `c = x'0f'`,
    `c = 1 AND c = 2`, `c > 1 AND c IN (1)`, `(c = 1 OR c > 2)`, `c = 1 OR c = 2`, `z = 1`, ``,
  ])("%s pre-checks nothing", (whereText) => {
    expect(keysOf(whereText)).toBeNull();
  });
});
