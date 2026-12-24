import { lexSql } from "../components/format/sqlTokens";
import { classifyStatement } from "./statementKind";

const FULL_READ_WORDS = new Set(["where", "prewhere", "group", "order", "distinct", "join", "having", "union", "intersect", "except"]);

/** Whether the size matters: a plain `SELECT … FROM t` stops at the row cap, whatever the table holds. */
export function mayReadEverything(statementText: string): boolean {
  if (classifyStatement(statementText, "clickhouse").changesData) return false;
  const tokens = lexSql(statementText, "clickhouse").tokens;
  const firstWord = tokens.find((token) => token.kind === "word")?.value;
  if (firstWord !== "select" && firstWord !== "with") return false;
  // a parenthesis is a function (maybe an aggregate) or a subquery
  return tokens.some((token) => token.value === "(" || (token.kind === "word" && FULL_READ_WORDS.has(token.value)));
}

export function describeRows(rows: number): string {
  return rows >= 1e12 ? `${(rows / 1e12).toFixed(1)} trillion` : `${(rows / 1e9).toFixed(1)} billion`;
}
