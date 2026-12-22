import { describe, expect, it } from "vitest";
import { nextOrderByText, sortKeysFromOrderBy } from "./orderBy";

describe("nextOrderByText", () => {
  it("cycles asc, desc, none for a plain click", () => {
    expect(nextOrderByText("", "id", false, "postgres")).toBe('"id" ASC');
    expect(nextOrderByText('"id" ASC', "id", false, "postgres")).toBe('"id" DESC');
    expect(nextOrderByText('"id" DESC', "id", false, "postgres")).toBe("");
  });
  it("replaces other keys on a plain click and keeps them on shift-click", () => {
    expect(nextOrderByText('"a" ASC', "b", false, "postgres")).toBe('"b" ASC');
    expect(nextOrderByText('"a" ASC', "b", true, "postgres")).toBe('"a" ASC, "b" ASC');
    expect(nextOrderByText('"a" ASC, lower(c)', "a", true, "postgres")).toBe('"a" DESC, lower(c)');
    expect(nextOrderByText('"a" DESC, "b" ASC', "a", true, "postgres")).toBe('"b" ASC');
  });
  it("reads unquoted names and quotes ClickHouse names with backticks", () => {
    expect(nextOrderByText("created_at", "created_at", false, "postgres")).toBe('"created_at" DESC');
    expect(nextOrderByText("", "we`ird", false, "clickhouse")).toBe("`we\\`ird` ASC");
  });
  it("does not split on commas inside parentheses or quotes", () => {
    expect(nextOrderByText("coalesce(a, b) DESC, \"x,y\"", "x,y", true, "postgres")).toBe('coalesce(a, b) DESC, "x,y" DESC');
  });
});

describe("sortKeysFromOrderBy", () => {
  const columns = [{ name: "id", type: "int4" }, { name: "name", type: "text" }];
  it("maps readable items to column indexes and skips expressions", () => {
    expect(sortKeysFromOrderBy('name DESC, lower(id), "id"', columns)).toEqual([
      { columnIndex: 1, direction: "desc" }, { columnIndex: 0, direction: "asc" },
    ]);
  });
});
