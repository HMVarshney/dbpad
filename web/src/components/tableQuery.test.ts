import { describe, expect, it } from "vitest";
import { buildTableQuery } from "./tableQuery";

describe("buildTableQuery", () => {
  it("is a plain select for an untouched table, with quoted names", () => {
    expect(buildTableQuery({ schema: "my schema", name: 'we"ird', where: "", orderBy: "" }, "postgres"))
      .toBe('SELECT * FROM "my schema"."we""ird"');
  });

  it("uses the WHERE text as typed and puts ORDER BY on its own line", () => {
    expect(buildTableQuery(
      { schema: "public", name: "orders", where: " status = 'open' -- c ", orderBy: "created_at DESC, id;" }, "postgres",
    )).toBe("SELECT * FROM \"public\".\"orders\"\nWHERE status = 'open' -- c\nORDER BY created_at DESC, id");
  });

  it("does not parenthesize or rewrite the WHERE text (there is no second filter source)", () => {
    expect(buildTableQuery({
      schema: "public", name: "orders", where: `a = 1 OR b = 2 AND "user_id" = 5`, orderBy: "id",
    }, "postgres")).toBe('SELECT * FROM "public"."orders"\nWHERE a = 1 OR b = 2 AND "user_id" = 5\nORDER BY id');
  });

  it("builds ClickHouse backtick names", () => {
    expect(buildTableQuery({ schema: "d`b", name: "ev`ents", where: "`id` = 7 AND x > 1;", orderBy: "ts DESC" }, "clickhouse"))
      .toBe("SELECT * FROM `d\\`b`.`ev\\`ents`\nWHERE `id` = 7 AND x > 1\nORDER BY ts DESC");
  });
});
