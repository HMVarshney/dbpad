// The mock must evaluate every WHERE form the UI generates (column-filter popover, foreign-key navigation, migration).
import { describe, expect, it } from "vitest";
import { buildColumnTerm } from "../src/components/columnFilters.ts";
import { replaceColumnTerms } from "../src/components/whereTerms.ts";
import { rowMatchesWhere, splitTopLevel } from "./mock-where.mjs";

const COLUMN_INDEX = { id: 0, name: 1, note: 2 };
const ROWS = [
  [1, "alice", null],
  [2, "Bob", "it's"],
  [3, "carol", "back\\slash"],
  [4, "dave", "line\nbreak"],
  [5, "50%_off", "x"],
];
const idsMatching = (whereText, dialect = "postgres") => ROWS.filter((row) => rowMatchesWhere(whereText, row, COLUMN_INDEX, dialect)).map((row) => row[0]);
const termIds = (columnName, columnType, condition, dialect = "postgres") => idsMatching(buildColumnTerm(columnName, columnType, condition, dialect), dialect);

describe("mock WHERE evaluation of generated terms", () => {
  it("comparisons", () => {
    expect(termIds("id", "int8", { operator: "=", value: "3" })).toEqual([3]);
    expect(termIds("id", "int8", { operator: "!=", value: "3" })).toEqual([1, 2, 4, 5]);
    expect(termIds("id", "int8", { operator: ">=", value: "4" })).toEqual([4, 5]);
    expect(termIds("name", "text", { operator: "=", value: "Bob" })).toEqual([2]);
    expect(termIds("name", "text", { operator: "=", value: "bob" })).toEqual([]);
    expect(termIds("note", "text", { operator: "=", value: "it's" })).toEqual([2]);
    expect(termIds("note", "text", { operator: "=", value: "back\\slash" })).toEqual([3]);
    expect(termIds("note", "text", { operator: "=", value: "line\nbreak" })).toEqual([4]);
  });
  it("IN lists with and without NULL, NULL tests", () => {
    expect(termIds("id", "int8", { operator: "in", values: ["1", "5"], includeNull: false })).toEqual([1, 5]);
    expect(termIds("note", "text", { operator: "in", values: ["x", "it's"], includeNull: true })).toEqual([1, 2, 5]);
    expect(termIds("note", "text", { operator: "in", values: [], includeNull: true })).toEqual([1]);
    expect(termIds("note", "text", { operator: "isNull" })).toEqual([1]);
    expect(termIds("note", "text", { operator: "isNotNull" })).toEqual([2, 3, 4, 5]);
  });
  it("contains / starts with, escaping LIKE characters", () => {
    expect(termIds("name", "text", { operator: "contains", value: "BO" })).toEqual([2]);
    expect(termIds("name", "text", { operator: "contains", value: "50%_" })).toEqual([5]);
    expect(termIds("name", "text", { operator: "contains", value: "%" })).toEqual([5]);
    expect(termIds("name", "text", { operator: "startsWith", value: "ca" })).toEqual([3]);
    expect(termIds("note", "text", { operator: "contains", value: "\\" })).toEqual([3]);
  });
  it("ClickHouse spellings", () => {
    expect(termIds("note", "String", { operator: "=", value: "it's" }, "clickhouse")).toEqual([2]);
    expect(termIds("note", "String", { operator: "=", value: "back\\slash" }, "clickhouse")).toEqual([3]);
    expect(termIds("note", "String", { operator: "in", values: ["x"], includeNull: true }, "clickhouse")).toEqual([1, 5]);
    expect(termIds("name", "String", { operator: "contains", value: "BO" }, "clickhouse")).toEqual([2]);
    expect(termIds("name", "String", { operator: "startsWith", value: "Bo" }, "clickhouse")).toEqual([2]);
    expect(termIds("name", "String", { operator: "startsWith", value: "bo" }, "clickhouse")).toEqual([]);
  });
  it("injection text is just a string", () => {
    expect(termIds("name", "text", { operator: "=", value: "x'); DROP TABLE t; --" })).toEqual([]);
  });
  it("several terms, free text and keyword case", () => {
    expect(idsMatching(`"id" > 1 AND "name" LIKE '%o%' and note is not null`)).toEqual([2, 3, 5]);
    expect(idsMatching("id > 3")).toEqual([4, 5]);
  });
  it("the text the popover writes after replacing a column's terms", () => {
    let whereText = replaceColumnTerms("id > 1", "name", buildColumnTerm("name", "text", { operator: "in", values: ["Bob", "carol"], includeNull: false }, "postgres"), "postgres");
    expect(idsMatching(whereText)).toEqual([2, 3]);
    whereText = replaceColumnTerms(whereText, "name", buildColumnTerm("name", "text", { operator: "=", value: "carol" }, "postgres"), "postgres");
    expect(whereText).toBe(`id > 1 AND "name" = 'carol'`);
    expect(idsMatching(whereText)).toEqual([3]);
  });
  it("splitTopLevel respects quotes and parentheses", () => {
    expect(splitTopLevel(`a = 'x AND y' AND (b AND c) AND d`, "and")).toEqual(["a = 'x AND y'", "(b AND c)", "d"]);
  });
});
