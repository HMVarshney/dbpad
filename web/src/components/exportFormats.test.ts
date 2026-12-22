import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import type { CellValue } from "../types";
import { serializeRows, type ExportOptions } from "./exportFormats";

const GOLDEN_DIRECTORY = new URL("../../../internal/dataexport/testdata/", import.meta.url);
const input = JSON.parse(readFileSync(new URL("input.json", GOLDEN_DIRECTORY), "utf8")) as {
  columns: string[]; rows: CellValue[][];
};
const base: Omit<ExportOptions, "format"> = { nullAsBackslashN: false, tableName: "", dialect: "postgres" };

// the same cases as goldenCases in internal/dataexport/dataexport_test.go
const CASES: Record<string, ExportOptions> = {
  "csv.txt": { ...base, format: "csv" },
  "csv-nullbs.txt": { ...base, format: "csv", nullAsBackslashN: true },
  "tsv.txt": { ...base, format: "tsv" },
  "tsv-nullbs.txt": { ...base, format: "tsv", nullAsBackslashN: true },
  "json.txt": { ...base, format: "json" },
  "jsonl.txt": { ...base, format: "jsonl" },
  "sql-postgres.txt": { ...base, format: "sql", tableName: "public.items" },
  "sql-clickhouse.txt": { ...base, format: "sql", dialect: "clickhouse", tableName: "analytics.items" },
  "sql-exported.txt": { ...base, format: "sql" },
  "markdown.txt": { ...base, format: "markdown" },
};

describe("export serializers match the Go golden files", () => {
  for (const [fileName, options] of Object.entries(CASES)) {
    it(fileName, () => {
      const expected = readFileSync(new URL(fileName, GOLDEN_DIRECTORY), "utf8");
      expect(serializeRows(input.columns, input.rows, options).join("")).toBe(expected);
    });
  }
});

describe("serializer details", () => {
  it("escapes CSV quotes, commas and newlines (RFC 4180)", () => {
    expect(serializeRows(["a"], [['he said "hi", ok\n']], { ...base, format: "csv" }).join("")).toBe('a\r\n"he said ""hi"", ok\n"\r\n');
  });
  it("doubles single quotes in Postgres SQL and escapes backslashes in ClickHouse SQL", () => {
    expect(serializeRows(["a"], [["it's \\"]], { ...base, format: "sql" }).join("")).toBe(`INSERT INTO "exported" ("a") VALUES ('it''s \\');\n`);
    expect(serializeRows(["a"], [["it's \\"]], { ...base, format: "sql", dialect: "clickhouse" }).join("")).toBe("INSERT INTO `exported` (`a`) VALUES ('it\\'s \\\\');\n");
  });
  it("escapes pipes and newlines in Markdown", () => {
    expect(serializeRows(["a|b"], [["x|y\nz"]], { ...base, format: "markdown" }).join("")).toBe("| a\\|b |\n| --- |\n| x\\|y<br>z |\n");
  });
  it("keeps integer-like column names in order in JSON", () => {
    expect(serializeRows(["2", "1"], [[1, 2]], { ...base, format: "jsonl" }).join("")).toBe('{"2":1,"1":2}\n');
  });
  it("writes an empty JSON array", () => {
    expect(serializeRows(["a"], [], { ...base, format: "json" }).join("")).toBe("[]\n");
  });
});
