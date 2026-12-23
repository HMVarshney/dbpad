import { describe, expect, it } from "vitest";
import type { SchemaObject } from "../types";
import { completionTarget, nameInSql, tableOptions } from "./tableCompletion";

describe("completionTarget", () => {
  it("finds the typed name and its qualifier", () => {
    expect(completionTarget("select * from or")).toEqual({ qualifier: "", prefix: "or", expectsTable: true });
    expect(completionTarget("select * from sales.")).toEqual({ qualifier: "sales", prefix: "", expectsTable: true });
  });
  it("knows where a table is expected", () => {
    for (const text of ["from ", "FROM\n  ", "left join ", "insert into ", "update ", "from orders, ", "from sales.orders o, users as u, "]) {
      expect(completionTarget(`${text}x`)?.expectsTable, text).toBe(true);
    }
    for (const text of ["select ", "from orders where ", "from orders ", "select a, "]) {
      expect(completionTarget(`${text}x`)?.expectsTable, text).toBe(false);
    }
  });
  it("completes a table name that starts with a digit", () => {
    expect(completionTarget("select * from 2024_or")).toEqual({ qualifier: "", prefix: "2024_or", expectsTable: true });
  });
  it("stays out of quoted names, numbers and three-part names", () => {
    for (const text of ['from "or', "from `or", "limit 10", "from a.b.c"]) expect(completionTarget(text), text).toBeUndefined();
  });
});

describe("nameInSql", () => {
  it("quotes only what needs it", () => {
    expect(nameInSql("orders", "postgres")).toBe("orders");
    expect(nameInSql("Orders", "postgres")).toBe('"Orders"');
    expect(nameInSql("Orders", "clickhouse")).toBe("Orders");
    expect(nameInSql("user", "postgres")).toBe('"user"');
    expect(nameInSql('we"ird', "postgres")).toBe('"we""ird"');
    expect(nameInSql("we`ird", "clickhouse")).toBe("`we\\`ird`");
  });
});

describe("tableOptions", () => {
  it("offers what can be selected from, with the schema when it is needed", () => {
    const objects: SchemaObject[] = [{ kind: "table", name: "orders" }, { kind: "function", name: "tax" }, { kind: "partition", name: "orders_01" }];
    expect(tableOptions(objects, "postgres", 1).map((option) => option.apply)).toEqual(["orders"]);
    expect(tableOptions(objects, "postgres", 1, "Sales").map((option) => option.apply)).toEqual(['"Sales".orders']);
  });
});
