/**
 * What a statement does, as far as a batch run cares (pure, built on the SQL lexer so comments, strings and `$$`
 * bodies are never mistaken for keywords). A guess from keywords, not a parser: functions with side effects
 * inside a SELECT count as reads.
 */
import { lexSql, type SqlToken } from "../components/format/sqlTokens";
import type { Kind } from "../types";

export interface StatementKind {
  /** Set when the statement depends on (or changes) the session's state, e.g. "SET" or "BEGIN". */
  sessionKeyword: string | null;
  /** Anything not clearly a read; session statements don't count. */
  changesData: boolean;
}

const SESSION_WORDS = new Set([
  "begin", "commit", "end", "rollback", "abort", "savepoint", "release", "set", "reset", "discard", "use", "prepare",
  "execute", "deallocate", "declare", "fetch", "move", "close", "listen", "unlisten", "lock",
]);
// "from" and "check" start reads only in ClickHouse (`FROM t SELECT …`, `CHECK TABLE t`); Postgres rejects both
const PLAIN_READ_WORDS = new Set(["show", "values", "table", "describe", "desc", "exists", "from", "check"]);
const DATA_CHANGE_WORDS = new Set(["insert", "update", "delete", "merge", "into"]);
const TEMPORARY_WORDS = new Set(["temp", "temporary"]);

/** The lexer does not know ClickHouse's `# …` / `#!…` line comments, so they are blanked before lexing. */
function codeTokens(statementText: string, kind: Kind): SqlToken[] {
  const dialect = kind === "clickhouse" ? "clickhouse" : "postgresql";
  let text = statementText;
  for (;;) {
    const tokens = lexSql(text, dialect).tokens;
    const hashComment = dialect === "clickhouse"
      ? tokens.find((token) => token.kind === "symbol" && token.value === "#" && /[ !]/.test(text[token.end] ?? " "))
      : undefined;
    if (!hashComment) return tokens.filter((token) => token.kind !== "lineComment" && token.kind !== "blockComment");
    const lineEnd = text.indexOf("\n", hashComment.start);
    const commentEnd = lineEnd < 0 ? text.length : lineEnd;
    text = text.slice(0, hashComment.start) + " ".repeat(commentEnd - hashComment.start) + text.slice(commentEnd);
  }
}

function sessionKeywordOf(words: readonly string[]): string | null {
  const [firstWord = "", secondWord = ""] = words;
  if (SESSION_WORDS.has(firstWord)) return firstWord.toUpperCase();
  if (firstWord === "start" && secondWord === "transaction") return "START TRANSACTION";
  if (firstWord === "create") {
    const objectWord = words.slice(1).find((word) => !["or", "replace", "global", "local"].includes(word));
    if (objectWord && TEMPORARY_WORDS.has(objectWord)) return "CREATE TEMP";
  }
  if (firstWord === "select" || firstWord === "with") {
    const intoIndex = words.indexOf("into");
    if (intoIndex >= 0) {
      const targetWord = words.slice(intoIndex + 1).find((word) => word !== "global" && word !== "local");
      if (targetWord && TEMPORARY_WORDS.has(targetWord)) return "SELECT INTO TEMP";
    }
  }
  return null;
}

function changesData(words: readonly string[]): boolean {
  const firstWord = words[0];
  if (firstWord === "select") return words.includes("into");
  if (PLAIN_READ_WORDS.has(firstWord)) return false;
  if (firstWord === "explain") return words.includes("analyze") || words.includes("analyse");
  if (firstWord === "with") return words.some((word) => DATA_CHANGE_WORDS.has(word));
  return true;
}

export function classifyStatement(statementText: string, kind: Kind): StatementKind {
  const tokens = codeTokens(statementText, kind);
  const words = tokens.filter((token) => token.kind === "word").map((token) => token.value);
  if (words.length === 0) return { sessionKeyword: null, changesData: false };
  const sessionKeyword = sessionKeywordOf(words);
  // EXECUTE runs a prepared statement that may write anything
  return { sessionKeyword, changesData: sessionKeyword === null ? changesData(words) : sessionKeyword === "EXECUTE" };
}
