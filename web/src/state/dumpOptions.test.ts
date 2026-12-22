import { describe, expect, it } from "vitest";
import {
  buildExportRequest, confirmationSatisfied, DEFAULT_EXPORT_OPTIONS, DEFAULT_RESTORE_OPTIONS, defaultDumpFileName, exportScopeProblem,
  formatBytes, looksLikeReadStatement, normalizeRestoreOptions, parseTableList, progressPercent, restoreBlockReason, restoreOptionNotes, restoreSummary,
} from "./dumpOptions";

const writable = { kind: "postgres" as const, readOnly: false, prod: false };

describe("restore safety", () => {
  it("refuses read-only profiles with the way out", () => {
    expect(restoreBlockReason({ ...writable, readOnly: true }, "/a.sql", "db")).toMatch(/Turn read-only off/);
  });
  it("refuses ClickHouse, a missing file and a missing database", () => {
    expect(restoreBlockReason({ ...writable, kind: "clickhouse" }, "/a.sql", "db")).toMatch(/Postgres/);
    expect(restoreBlockReason(writable, "", "db")).toMatch(/file/);
    expect(restoreBlockReason(writable, "/a.sql", "")).toMatch(/database/);
    expect(restoreBlockReason(writable, "/a.sql", "db")).toBeNull();
  });
  it("needs the exact database name on prod", () => {
    expect(confirmationSatisfied({ prod: true }, "orders", "")).toBe(false);
    expect(confirmationSatisfied({ prod: true }, "orders", "order")).toBe(false);
    expect(confirmationSatisfied({ prod: true }, "orders", "orders")).toBe(true);
    expect(confirmationSatisfied({ prod: false }, "orders", "")).toBe(true);
  });
});

describe("restore options", () => {
  it("defaults to single transaction + stop on first error, clean off", () => {
    expect(DEFAULT_RESTORE_OPTIONS).toMatchObject({ singleTransaction: true, stopOnError: true, clean: false });
  });
  it("drops options a plain dump cannot use and jobs where they do not apply", () => {
    const normalized = normalizeRestoreOptions("plain", { ...DEFAULT_RESTORE_OPTIONS, clean: true, jobs: 4, singleTransaction: false });
    expect(normalized).toMatchObject({ clean: false, noOwner: false, jobs: 1 });
    expect(normalizeRestoreOptions("custom", { ...DEFAULT_RESTORE_OPTIONS, singleTransaction: false, jobs: 4 }).jobs).toBe(4);
    expect(normalizeRestoreOptions("custom", { ...DEFAULT_RESTORE_OPTIONS, singleTransaction: true, jobs: 4 }).jobs).toBe(1);
  });
  it("explains rollback and the forced stop-on-error", () => {
    const notes = restoreOptionNotes("plain", { ...DEFAULT_RESTORE_OPTIONS, stopOnError: false });
    expect(notes.join(" ")).toMatch(/rolled back/);
    expect(notes.join(" ")).toMatch(/stop-on-error is applied/);
  });
  it("summarizes file, size, target and options", () => {
    const summary = restoreSummary({ filePath: "/d.sql", sizeBytes: 186208700, format: "plain", connectionName: "Local", database: "x", options: DEFAULT_RESTORE_OPTIONS });
    expect(summary.find((line) => line.label === "Target")?.value).toBe("Local · x");
    expect(summary.find((line) => line.label === "Size")?.value).toBe("178 MB");
  });
});

describe("pg_dump export", () => {
  it("names the file after the database", () => {
    expect(defaultDumpFileName("sales", "plain")).toBe("sales_dump.sql");
    expect(defaultDumpFileName("sales", "custom")).toBe("sales_dump.dump");
  });
  it("parses table lists", () => {
    expect(parseTableList("public.a, b\nx.y.z\n\n")).toEqual([
      { schema: "public", name: "a" }, { schema: "public", name: "b" }, { schema: "x", name: "y.z" },
    ]);
  });
  it("validates scope and builds the request", () => {
    expect(exportScopeProblem({ kind: "schema", schema: " " })).toMatch(/schema/);
    expect(exportScopeProblem({ kind: "tables", tables: [] })).toMatch(/table/);
    expect(exportScopeProblem({ kind: "database" })).toBeNull();
    const request = buildExportRequest({
      profileId: "p", database: "d", scope: { kind: "schema", schema: "s" }, options: DEFAULT_EXPORT_OPTIONS, outputPath: "/o.sql",
    });
    expect(request).toMatchObject({ schemas: ["s"], tables: [], noOwner: true, noPrivileges: true, inserts: false, clean: false, content: "all" });
  });
});

describe("progress", () => {
  it("is unknown without a total and capped at 100", () => {
    expect(progressPercent(5, 0)).toBeNull();
    expect(progressPercent(50, 200)).toBe(25);
    expect(progressPercent(300, 200)).toBe(100);
  });
  it("formats sizes", () => {
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
  });
});

describe("All rows is offered for read statements only", () => {
  it("accepts SELECT / WITH … SELECT / SHOW and ignores leading comments", () => {
    for (const sql of ["select 1", "-- c\n  SELECT * FROM t", "with a as (select 1) select * from a", "show tables", "values (1)", "table t"]) {
      expect(looksLikeReadStatement(sql), sql).toBe(true);
    }
  });
  it("refuses writes, RETURNING writes and SELECT INTO", () => {
    for (const sql of ["insert into t values (1) returning id", "update t set a = 1 returning a", "delete from t", "with c as (delete from t returning *) select * from c", "select 1 into x", "create table t as select 1", ""]) {
      expect(looksLikeReadStatement(sql), sql).toBe(false);
    }
  });
});
