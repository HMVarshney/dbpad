import { describe, expect, it } from "vitest";
import { tablesInStatement } from "./statementTables";

/** `|` marks the cursor. */
function read(marked: string, dialect: "postgres" | "clickhouse" = "postgres") {
  const { tables, namesAlias } = tablesInStatement(marked.replace("|", ""), marked.indexOf("|"), dialect);
  return { tables: tables.map(({ schema, name, alias }) => `${schema}.${name} ${alias}`.trim()), namesAlias };
}

describe("tablesInStatement", () => {
  it("reads tables written after the cursor, with schema and alias", () => {
    expect(read("select | from sales.orders as o join users u on o.id = u.id").tables).toEqual(["sales.orders o", ".users u"]);
    expect(read("select | from orders, users u where true").tables).toEqual([".orders", ".users u"]);
    expect(read("update orders set |").tables).toEqual([".orders"]);
    expect(read("insert into orders (|").tables).toEqual([".orders"]);
  });
  it("only looks at the statement under the cursor", () => {
    expect(read("select 1 from a; select | from b; select 1 from c").tables).toEqual([".b"]);
  });
  it("ignores strings, comments, subqueries and table functions", () => {
    expect(read("select '; from x', | from (select 1 from inner_t) /* from y */").tables).toEqual([".inner_t"]);
    expect(read("select | from numbers(10)", "clickhouse").tables).toEqual([]);
  });
  it("folds and unquotes names like the server does", () => {
    expect(read('select | from Orders join "My ""T""" t on true').tables).toEqual([".orders", '.My "T" t']);
    expect(read("select | from Orders join `1_t` on 1", "clickhouse").tables).toEqual([".Orders", ".1_t"]);
  });
  it("knows when an alias is being named", () => {
    expect(read("select * from orders o|").namesAlias).toBe(true);
    expect(read("select * from orders wh|").namesAlias).toBe(true);
    expect(read("select * from orders where o|").namesAlias).toBe(false);
  });
});
