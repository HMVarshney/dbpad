import { quoteIdentifier, type SqlDialect } from "../columnFilters";
import type { ObjectKind, SearchHit } from "../../types";

/** Schema (Postgres) or database (ClickHouse) qualified, quoted name: `"s"."t"` / `` `db`.`t` ``. */
export function qualifiedName(dialect: SqlDialect, schemaOrDatabase: string, name: string): string {
  const quotedName = quoteIdentifier(name, dialect);
  return schemaOrDatabase ? `${quoteIdentifier(schemaOrDatabase, dialect)}.${quotedName}` : quotedName;
}

/** Kinds that `SELECT * FROM` works on. */
const SELECTABLE_KINDS: ReadonlySet<ObjectKind> = new Set<ObjectKind>([
  "table", "partitioned_table", "partition", "view", "materialized_view", "foreign_table", "sequence", "dictionary",
]);

export function isSelectable(kind: ObjectKind): boolean {
  return SELECTABLE_KINDS.has(kind);
}

/** Kinds `/object` can describe (columns, keys, ...); routines and types give 422. */
const DESCRIBABLE_KINDS: ReadonlySet<ObjectKind> = new Set<ObjectKind>([
  "table", "partitioned_table", "partition", "view", "materialized_view", "foreign_table", "sequence", "dictionary",
]);

export function isDescribable(kind: ObjectKind): boolean {
  return DESCRIBABLE_KINDS.has(kind);
}

export function selectAllSql(dialect: SqlDialect, schemaOrDatabase: string, name: string): string {
  return `SELECT * FROM ${qualifiedName(dialect, schemaOrDatabase, name)}`;
}

/** The schema/database part of a search hit (ClickHouse: the database; hits of global objects have none). */
export function hitSchema(hit: SearchHit): string {
  return hit.schema || hit.database;
}
