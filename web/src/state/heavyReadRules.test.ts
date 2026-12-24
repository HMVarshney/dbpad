import { describe, expect, it } from "vitest";
import { describeRows, mayReadEverything } from "./heavyReadRules";

describe("mayReadEverything", () => {
  it("skips reads that stop at the row cap", () => {
    for (const sql of ["select * from t", "select a, b from db.t limit 5", "show tables", "describe t"]) expect(mayReadEverything(sql), sql).toBe(false);
  });
  it("checks filters, sorts, aggregates, joins and subqueries", () => {
    for (const sql of [
      "select * from t where a = 1 limit 5", "SELECT * FROM t ORDER BY a", "select sum(a) from t", "select distinct a from t",
      "select * from a join b using a", "with x as (select 1) select * from x",
    ]) expect(mayReadEverything(sql), sql).toBe(true);
  });
  it("leaves writes to their own confirmation and is not fooled by text", () => {
    expect(mayReadEverything("insert into t select * from u where a = 1")).toBe(false);
    expect(mayReadEverything("select 'where (' from t -- order by")).toBe(false);
  });
});

it("rounds row counts", () => {
  expect(describeRows(3_240_000_000)).toBe("3.2 billion");
  expect(describeRows(1.5e12)).toBe("1.5 trillion");
});
