import type { SqlDialect } from "./columnFilters";
import { qualifiedName } from "./explorer/quoting";

export interface TableQueryParts {
  schema: string;
  name: string;
  where: string;
  orderBy: string;
}

/** `SELECT * FROM <table>`: the table tab's base statement (also what the column-values popover groups over). */
export function tableBaseSql(schema: string, name: string, dialect: SqlDialect): string {
  return `SELECT * FROM ${qualifiedName(dialect, schema, name)}`;
}

/**
 * The table tab's query: `SELECT * FROM <table> [WHERE <where>] [ORDER BY <order by>]`. The WHERE text is used as
 * typed (column filters and foreign-key navigation write into it, there is no second filter source). Clauses sit on
 * their own lines so a trailing `--` comment in the WHERE text cannot swallow the ORDER BY.
 */
export function buildTableQuery(parts: TableQueryParts, dialect: SqlDialect): string {
  const whereText = parts.where.trim().replace(/;+\s*$/, "");
  const orderByText = parts.orderBy.trim().replace(/;+\s*$/, "");
  const sqlLines = [tableBaseSql(parts.schema, parts.name, dialect)];
  if (whereText !== "") sqlLines.push(`WHERE ${whereText}`);
  if (orderByText !== "") sqlLines.push(`ORDER BY ${orderByText}`);
  return sqlLines.join("\n");
}
