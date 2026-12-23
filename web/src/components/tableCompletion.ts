import type { Completion } from "@codemirror/autocomplete";
import type { DescribedColumn, ObjectKind, SchemaObject } from "../types";
import { quoteIdentifier, type SqlDialect } from "./columnFilters";

export interface CompletionTarget {
  /** The name before the dot (`sales.or`), or "". */
  qualifier: string;
  /** What is typed of the name itself. */
  prefix: string;
  /** The word follows FROM, JOIN, … so a table is the likely answer. */
  expectsTable: boolean;
}

const TABLE_POSITION = /\b(?:from|join|into|update|table|truncate|describe|optimize)\s+(?:[\w$.]+(?:\s+(?:as\s+)?\w+)?\s*,\s*)*$/i;
const COMPLETED_KINDS: ReadonlySet<ObjectKind> = new Set<ObjectKind>([
  "table", "partitioned_table", "view", "materialized_view", "foreign_table", "dictionary",
]);
export const RESERVED_WORDS: ReadonlySet<string> = new Set((
  "all analyse analyze and any array as asc asymmetric authorization between binary both case cast check collate collation column "
  + "concurrently constraint create cross current_catalog current_date current_role current_schema current_time current_timestamp "
  + "current_user default deferrable desc distinct do else end except false fetch for foreign freeze from full grant group having "
  + "ilike in initially inner intersect into is isnull join lateral leading left like limit localtime localtimestamp natural not "
  + "notnull null offset on only or order outer overlaps placing primary references returning right select session_user similar "
  + "some symmetric system_user table tablesample then to trailing true union unique user using variadic verbose when where window with"
).split(" "));

/** What is being typed at the end of `textBefore`; undefined when no name can be completed there. */
export function completionTarget(textBefore: string): CompletionTarget | undefined {
  const typed = /(?:([A-Za-z_][\w$]*)\.)?([\w$]*)$/.exec(textBefore);
  if (!typed) return undefined;
  const [typedText, qualifier = "", prefix] = typed;
  const leading = textBefore.slice(0, textBefore.length - typedText.length);
  const expectsTable = TABLE_POSITION.test(leading);
  if (/["'`.]$/.test(leading) || (/^\d/.test(prefix) && !expectsTable)) return undefined;
  return { qualifier, prefix, expectsTable };
}

/** Quotes a name only when the server would misread it bare. */
export function nameInSql(name: string, dialect: SqlDialect): string {
  const isPlain = dialect === "postgres" ? /^[a-z_][a-z0-9_$]*$/.test(name) : /^[A-Za-z_]\w*$/.test(name);
  return isPlain && !RESERVED_WORDS.has(name.toLowerCase()) ? name : quoteIdentifier(name, dialect);
}

/** `writtenSchema` is put before the name; leave it out for tables that resolve without one. */
export function tableOptions(objects: readonly SchemaObject[], dialect: SqlDialect, boost: number, writtenSchema?: string): Completion[] {
  return objects.filter((object) => COMPLETED_KINDS.has(object.kind)).map((object) => ({
    label: object.name,
    apply: (writtenSchema ? `${nameInSql(writtenSchema, dialect)}.` : "") + nameInSql(object.name, dialect),
    detail: writtenSchema ?? (object.kind.endsWith("view") ? "view" : "table"),
    type: "class",
    boost,
  }));
}

/** `writtenTable` is put before the name, for a column that several tables of the statement have. */
export function columnOptions(columns: readonly DescribedColumn[], dialect: SqlDialect, boost: number, writtenTable?: (column: string) => string | undefined): Completion[] {
  return columns.map((column) => {
    const table = writtenTable?.(column.name);
    return {
      label: column.name,
      apply: (table ? `${nameInSql(table, dialect)}.` : "") + nameInSql(column.name, dialect),
      detail: table ? `${column.type} · ${table}` : column.type,
      type: "property",
      boost,
    };
  });
}

export function schemaOptions(names: readonly string[], dialect: SqlDialect, boost: number): Completion[] {
  return names.map((name) => ({
    label: name, apply: nameInSql(name, dialect), detail: dialect === "clickhouse" ? "database" : "schema", type: "namespace", boost,
  }));
}
