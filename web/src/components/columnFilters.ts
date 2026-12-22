import type { SortKey } from "./sqlWrap";
import { stringLiteral, valueTextLiteral } from "./sqlLiterals";

/** SQL dialect of the result's profile; decides identifier quoting and literal syntax. */
export type SqlDialect = "postgres" | "clickhouse";

export type ComparisonOperator = "=" | "!=" | "<" | ">" | "<=" | ">=" | "contains" | "startsWith";

export const COMPARISON_OPERATORS: readonly { operator: ComparisonOperator; label: string }[] = [
  { operator: "=", label: "=" },
  { operator: "!=", label: "≠" },
  { operator: "<", label: "<" },
  { operator: ">", label: ">" },
  { operator: "<=", label: "≤" },
  { operator: ">=", label: "≥" },
  { operator: "contains", label: "contains" },
  { operator: "startsWith", label: "starts with" },
];

/** What the column-filter popover (or a migrated chip) says about one column; it becomes one WHERE term. */
export type ColumnCondition =
  | { operator: ComparisonOperator; value: string }
  | { operator: "isNull" }
  | { operator: "isNotNull" }
  | { operator: "in"; values: readonly string[]; includeNull: boolean };

export const VALUES_LIMIT = 100;

export function quoteIdentifier(identifier: string, dialect: SqlDialect): string {
  if (dialect === "postgres") return `"${identifier.replace(/"/g, '""')}"`;
  return `\`${identifier.replace(/\\/g, "\\\\").replace(/`/g, "\\`")}\``;
}

/** Escapes `\`, `%` and `_` so the value matches literally inside a LIKE pattern (backslash is the default escape). */
export function escapeLikePattern(text: string): string {
  return text.replace(/[\\%_]/g, (specialCharacter) => `\\${specialCharacter}`);
}

function statementWithoutTerminator(originalSql: string): string {
  return originalSql.trim().replace(/;\s*$/, "");
}

const COMPARISON_SQL: Record<"=" | "!=" | "<" | ">" | "<=" | ">=", string> = {
  "=": "=", "!=": "<>", "<": "<", ">": ">", "<=": "<=", ">=": ">=",
};

/**
 * The WHERE term for one column condition, values inlined as literals (`sqlLiterals.ts`). Empty string when the
 * condition selects nothing to write (an empty value list without NULL).
 * contains / starts with: Postgres `col::text ILIKE '%x%'` (both case-insensitive); ClickHouse
 * `toString(col) ILIKE '%x%'` (case-insensitive) and `toString(col) LIKE 'x%'` (case-sensitive), as before.
 */
export function buildColumnTerm(columnName: string, columnType: string, condition: ColumnCondition, dialect: SqlDialect): string {
  const quotedColumn = quoteIdentifier(columnName, dialect);
  const textColumn = dialect === "postgres" ? `${quotedColumn}::text` : `toString(${quotedColumn})`;
  switch (condition.operator) {
    case "isNull":
      return `${quotedColumn} IS NULL`;
    case "isNotNull":
      return `${quotedColumn} IS NOT NULL`;
    case "contains":
      return `${textColumn} ILIKE ${stringLiteral(`%${escapeLikePattern(condition.value)}%`, dialect)}`;
    case "startsWith":
      return `${textColumn} ${dialect === "postgres" ? "ILIKE" : "LIKE"} ${stringLiteral(`${escapeLikePattern(condition.value)}%`, dialect)}`;
    case "in": {
      const literals = condition.values.map((valueText) => valueTextLiteral(valueText, columnType, dialect));
      const inTerm =
        literals.length === 0 ? "" : literals.length === 1 ? `${quotedColumn} = ${literals[0]}` : `${quotedColumn} IN (${literals.join(", ")})`;
      if (!condition.includeNull) return inTerm;
      return inTerm === "" ? `${quotedColumn} IS NULL` : `(${inTerm} OR ${quotedColumn} IS NULL)`;
    }
    default:
      return `${quotedColumn} ${COMPARISON_SQL[condition.operator]} ${valueTextLiteral(condition.value, columnType, dialect)}`;
  }
}

/**
 * Wraps the original statement so sort and the WHERE text apply server-side. The statement sits on its own lines
 * so a trailing `--` comment cannot swallow the closing paren; the WHERE text is used as typed.
 */
export function buildWrappedQuery(originalSql: string, sortKeys: readonly SortKey[], filterText: string): string {
  const statementText = statementWithoutTerminator(originalSql);
  const trimmedFilter = filterText.trim();
  if (sortKeys.length === 0 && trimmedFilter === "") return originalSql;
  const sqlLines = ["SELECT * FROM (", statementText, ") AS dbpad_result"];
  if (trimmedFilter !== "") sqlLines.push(`WHERE ${trimmedFilter}`);
  if (sortKeys.length > 0) {
    const orderByItems = sortKeys.map((sortKey) => `${sortKey.columnIndex + 1} ${sortKey.direction.toUpperCase()}`);
    sqlLines.push(`ORDER BY ${orderByItems.join(", ")}`);
  }
  return sqlLines.join("\n");
}

/**
 * The "top values" query of a column's value list, most frequent first. `filterText` keeps only matching rows (the other
 * columns' filters and the typed search). It sits in an inner query, because ClickHouse would otherwise resolve a real
 * column named `value` or `rows` in it to the aliases of this SELECT.
 */
export function buildValuesSql(originalSql: string, columnName: string, dialect: SqlDialect, filterText = ""): string {
  const quotedColumn = quoteIdentifier(columnName, dialect);
  const sourceSql = statementWithoutTerminator(buildWrappedQuery(originalSql, [], filterText));
  return `SELECT ${quotedColumn} AS value, count(*) AS rows FROM (\n${sourceSql}\n) AS dbpad_values GROUP BY 1 ORDER BY 2 DESC LIMIT ${VALUES_LIMIT}`;
}
