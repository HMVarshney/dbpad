import { describe, expect, it } from "vitest";
import { classifyStatement } from "./statementKind";

const postgres = (statementText: string) => classifyStatement(statementText, "postgres");

describe("classifyStatement", () => {
  it.each([
    ["begin", "BEGIN"], ["START TRANSACTION", "START TRANSACTION"], ["commit", "COMMIT"], ["end", "END"], ["rollback to savepoint a", "ROLLBACK"],
    ["abort", "ABORT"], ["savepoint a", "SAVEPOINT"], ["release a", "RELEASE"], ["set search_path to x", "SET"], ["reset all", "RESET"],
    ["discard all", "DISCARD"], ["use db", "USE"], ["prepare p as select 1", "PREPARE"], ["deallocate p", "DEALLOCATE"],
    ["declare c cursor for select 1", "DECLARE"], ["fetch 1 from c", "FETCH"], ["move 1 in c", "MOVE"], ["close c", "CLOSE"],
    ["listen ch", "LISTEN"], ["unlisten *", "UNLISTEN"], ["lock table t", "LOCK"],
    ["create temp table t (a int)", "CREATE TEMP"], ["CREATE OR REPLACE TEMPORARY VIEW v AS SELECT 1", "CREATE TEMP"],
    ["create global temporary table t (a int)", "CREATE TEMP"], ["select * into temp t2 from t", "SELECT INTO TEMP"],
    ["select * into temporary table t2 from t", "SELECT INTO TEMP"],
    ["-- note\n/* more */ set x = 1", "SET"],
  ])("%s depends on the session and changes no data", (statementText, sessionKeyword) => {
    expect(postgres(statementText)).toEqual({ sessionKeyword, changesData: false });
  });

  it.each([
    "select 1", "SELECT 'insert into x; set y' AS a", "select \"into\" from t", "(select 1) union (select 2)", "show search_path",
    "values (1)", "table t", "describe t", "desc t", "exists table t", "explain delete from t", "explain (costs off) select 1",
    "with a as (select 1) select * from a", "select $$ begin; delete $$", "-- delete from t\nselect 1", "", "select settings from t",
  ])("%s is a read", (statementText) => {
    expect(postgres(statementText)).toEqual({ sessionKeyword: null, changesData: false });
  });

  it.each([
    "insert into t values (1)", "update t set a = 1", "delete from t", "truncate t", "drop table t", "create table t (a int)",
    "alter system set work_mem = '1MB'", "select * into t2 from t", "with d as (delete from t returning *) select * from d",
    "with a as (select 1) insert into t select * from a", "explain analyze delete from t", "explain (analyze, buffers) select 1",
    "call p()", "do $$ begin end $$", "vacuum", "grant select on t to u",
  ])("%s changes data", (statementText) => {
    expect(postgres(statementText)).toEqual({ sessionKeyword: null, changesData: true });
  });

  it("treats EXECUTE as both session state and a possible write", () => {
    expect(postgres("execute p(1)")).toEqual({ sessionKeyword: "EXECUTE", changesData: true });
  });

  it.each(["FROM t SELECT a", "CHECK TABLE t", "WITH 1 AS x SELECT x", "SELECT 1 FORMAT JSON"])("ClickHouse: %s is a read", (statementText) => {
    expect(classifyStatement(statementText, "clickhouse").changesData).toBe(false);
  });

  it.each([
    "INSERT INTO t VALUES (1)", "ALTER TABLE t DELETE WHERE 1", "DELETE FROM t WHERE 1", "OPTIMIZE TABLE t FINAL", "TRUNCATE TABLE t",
    "SYSTEM STOP MERGES", "KILL MUTATION WHERE 1", "RENAME TABLE a TO b", "EXCHANGE TABLES a AND b", "DETACH TABLE t", "-- note\ndrop table t",
  ])("ClickHouse: %s changes data", (statementText) => {
    expect(classifyStatement(statementText, "clickhouse").changesData).toBe(true);
  });

  it("skips ClickHouse # comments", () => {
    expect(classifyStatement("# don't\n#! it's\nSET max_threads = 1", "clickhouse").sessionKeyword).toBe("SET");
    expect(classifyStatement("select '# not a comment' from t # delete", "clickhouse")).toEqual({ sessionKeyword: null, changesData: false });
  });
});
