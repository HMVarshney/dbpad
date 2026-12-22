import type { SqlDialect } from "../components/columnFilters";
import type { CellValue, Column } from "../types";

export type ExplainMode = "plan" | "analyze";

export type ExplainBuild = { sql: string } | { problem: string };

/** Drops leading whitespace and SQL comments so the first keyword can be read. */
function withoutLeadingComments(statementText: string): string {
  let remaining = statementText;
  for (;;) {
    const trimmed = remaining.replace(/^\s+/, "");
    if (trimmed.startsWith("--")) {
      const lineEnd = trimmed.indexOf("\n");
      remaining = lineEnd < 0 ? "" : trimmed.slice(lineEnd + 1);
    } else if (trimmed.startsWith("/*")) {
      const commentEnd = trimmed.indexOf("*/");
      remaining = commentEnd < 0 ? "" : trimmed.slice(commentEnd + 2);
    } else {
      return trimmed;
    }
  }
}

function firstKeywordOf(statementText: string): string {
  return /^[a-z]+/i.exec(withoutLeadingComments(statementText))?.[0].toLowerCase() ?? "";
}

/** True for a statement that is itself an EXPLAIN (its result is shown as plan text). */
export function isExplainStatement(statementText: string): boolean {
  return firstKeywordOf(statementText) === "explain";
}

/** Statements Postgres can EXPLAIN without running them. */
const POSTGRES_PLAN_KEYWORDS = new Set(["select", "with", "values", "table", "insert", "update", "delete", "merge"]);
/** `EXPLAIN ANALYZE` executes the statement, so only these plain reads may use it (never WITH: it can hold DML). */
const ANALYZE_KEYWORDS = new Set(["select", "values", "table"]);
const CLICKHOUSE_PLAN_KEYWORDS = new Set(["select", "with"]);

/**
 * Builds the EXPLAIN statement for one statement of the editor, or says why it cannot.
 * - plan: Postgres `EXPLAIN`, ClickHouse `EXPLAIN indexes = 1`; nothing runs, so it is safe on any statement kind.
 * - analyze (Postgres only): `EXPLAIN (ANALYZE, BUFFERS)` really executes the statement, so it is refused for
 *   anything but a plain SELECT/VALUES/TABLE, and for SELECT … INTO (which creates a table).
 */
export function buildExplainSql(statementText: string, dialect: SqlDialect, mode: ExplainMode): ExplainBuild {
  const body = statementText.replace(/[\s;]+$/, "");
  const keyword = firstKeywordOf(body);
  if (keyword === "") return { problem: "There is no statement to explain." };
  if (keyword === "explain") return { problem: "This statement is already an EXPLAIN." };
  if (dialect === "clickhouse") {
    if (mode === "analyze") return { problem: "ClickHouse has no EXPLAIN ANALYZE; use Explain for the plan." };
    if (!CLICKHOUSE_PLAN_KEYWORDS.has(keyword)) return { problem: "ClickHouse can only explain SELECT statements." };
    return { sql: `EXPLAIN indexes = 1\n${body}` };
  }
  if (!POSTGRES_PLAN_KEYWORDS.has(keyword)) {
    return { problem: "EXPLAIN works on SELECT, VALUES, TABLE, WITH, INSERT, UPDATE, DELETE and MERGE statements." };
  }
  if (mode === "plan") return { sql: `EXPLAIN\n${body}` };
  if (!ANALYZE_KEYWORDS.has(keyword)) {
    return { problem: "Explain analyze runs the statement for real, so it is only offered for a plain SELECT. Use Explain for the plan." };
  }
  if (/\binto\b/i.test(body)) {
    return { problem: "Explain analyze is not offered for SELECT … INTO (it would create the table). Use Explain for the plan." };
  }
  return { sql: `EXPLAIN (ANALYZE, BUFFERS)\n${body}` };
}

/** The plan as plain text when the result is one text column of an EXPLAIN statement; otherwise null (show the grid). */
export function planTextOf(originalSql: string, columns: readonly Column[], rows: readonly CellValue[][]): string | null {
  if (!isExplainStatement(originalSql) || columns.length !== 1) return null;
  return rows.map((row) => (typeof row[0] === "string" ? row[0] : row[0] === null ? "" : JSON.stringify(row[0]))).join("\n");
}
