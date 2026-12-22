import { describe, expect, it } from "vitest";
import { buildExplainSql, isExplainStatement, planTextOf } from "./explainModel";

describe("buildExplainSql", () => {
  it("explains a Postgres statement without running it, for reads and writes alike", () => {
    expect(buildExplainSql("select * from users;", "postgres", "plan")).toEqual({ sql: "EXPLAIN\nselect * from users" });
    expect(buildExplainSql("  -- note\n  UPDATE users SET a = 1 ; \n", "postgres", "plan")).toEqual({
      sql: "EXPLAIN\n  -- note\n  UPDATE users SET a = 1",
    });
    expect(buildExplainSql("with x as (select 1) select * from x", "postgres", "plan")).toHaveProperty("sql");
  });

  it("analyzes only plain reads, because ANALYZE executes the statement", () => {
    expect(buildExplainSql("select 1", "postgres", "analyze")).toEqual({ sql: "EXPLAIN (ANALYZE, BUFFERS)\nselect 1" });
    expect(buildExplainSql("/* c */ values (1)", "postgres", "analyze")).toHaveProperty("sql");
    for (const writing of [
      "update t set a = 1", "delete from t", "insert into t values (1)", "with d as (delete from t returning *) select * from d",
      "select * into new_table from t", "SELECT a INTO b FROM t",
    ]) {
      expect(buildExplainSql(writing, "postgres", "analyze"), writing).toHaveProperty("problem");
    }
  });

  it("explains ClickHouse selects with index info and has no analyze", () => {
    expect(buildExplainSql("select 1;", "clickhouse", "plan")).toEqual({ sql: "EXPLAIN indexes = 1\nselect 1" });
    expect(buildExplainSql("select 1", "clickhouse", "analyze")).toHaveProperty("problem");
    expect(buildExplainSql("insert into t values (1)", "clickhouse", "plan")).toHaveProperty("problem");
  });

  it("refuses empty, comment-only, already-explained and non-explainable statements", () => {
    expect(buildExplainSql("   ", "postgres", "plan")).toHaveProperty("problem");
    expect(buildExplainSql("-- only a comment", "postgres", "plan")).toHaveProperty("problem");
    expect(buildExplainSql("explain select 1", "postgres", "plan")).toHaveProperty("problem");
    expect(buildExplainSql("create table t (a int)", "postgres", "plan")).toHaveProperty("problem");
    expect(buildExplainSql("vacuum", "postgres", "plan")).toHaveProperty("problem");
  });
});

describe("plan text", () => {
  const textColumn = [{ name: "QUERY PLAN", type: "text" }];
  it("recognises EXPLAIN statements through leading comments", () => {
    expect(isExplainStatement("-- hi\nEXPLAIN (ANALYZE) select 1")).toBe(true);
    expect(isExplainStatement("select 'explain'")).toBe(false);
  });
  it("joins a single-column explain result into lines, and leaves other results to the grid", () => {
    expect(planTextOf("EXPLAIN select 1", textColumn, [["Seq Scan on t"], ["  Filter: (a = 1)"], [null]])).toBe("Seq Scan on t\n  Filter: (a = 1)\n");
    expect(planTextOf("select 1", textColumn, [["x"]])).toBeNull();
    expect(planTextOf("EXPLAIN select 1", [...textColumn, { name: "b", type: "text" }], [["x", "y"]])).toBeNull();
  });
});
