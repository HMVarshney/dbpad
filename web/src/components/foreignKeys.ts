import type { CellValue, Column, ForeignKeys, IncomingForeignKey, OutgoingForeignKey } from "../types";
import { quoteIdentifier } from "./columnFilters";
import { cellValueLiteral } from "./sqlLiterals";

/** A way to open a table: where, and the WHERE text (`"col" = value AND …`, by column name) that selects the rows. */
export interface ForeignKeyJump {
  schema: string;
  table: string;
  where: string;
}

export type ForeignKeyJumpResult =
  | { ok: true; jump: ForeignKeyJump }
  | { ok: false; reason: string };

/** Index of the result column that is `columnNumber` of table `tableOid` (provenance from the query description). */
export function resultColumnIndexOf(columns: readonly Column[], tableOid: number, columnNumber: number): number {
  return columns.findIndex((column) => column.sourceTableOid === tableOid && column.sourceColumnNumber === columnNumber);
}

/** `"column" = <literal>`; the target column's type is unknown here, so strings are quoted (both databases coerce them). */
function equalsTerm(columnName: string, cellValue: CellValue): string {
  return `${quoteIdentifier(columnName, "postgres")} = ${cellValueLiteral(cellValue, "", "postgres")}`;
}

interface KeyPair { ownColumnName: string; ownColumnNumber: number; otherColumnName: string }

function jumpFor(
  keyPairs: readonly KeyPair[], other: { schema: string; table: string },
  columns: readonly Column[], row: readonly CellValue[], tableOid: number,
): ForeignKeyJumpResult {
  const whereTerms: string[] = [];
  for (const keyPair of keyPairs) {
    const columnIndex = resultColumnIndexOf(columns, tableOid, keyPair.ownColumnNumber);
    if (columnIndex < 0) {
      return { ok: false, reason: `Column "${keyPair.ownColumnName}" is not in this result, so the key cannot be followed.` };
    }
    const cellValue = row[columnIndex] ?? null;
    if (cellValue === null) return { ok: false, reason: `"${keyPair.ownColumnName}" is NULL in this row.` };
    whereTerms.push(equalsTerm(keyPair.otherColumnName, cellValue));
  }
  return { ok: true, jump: { schema: other.schema, table: other.table, where: whereTerms.join(" AND ") } };
}

/** The referenced row of `foreignKey`: target columns = this row's values (all columns of a multi-column key). */
export function outgoingJump(
  foreignKey: OutgoingForeignKey, columns: readonly Column[], row: readonly CellValue[], tableOid: number,
): ForeignKeyJumpResult {
  const keyPairs = foreignKey.columns.map((ownColumn, position) => ({
    ownColumnName: ownColumn.name, ownColumnNumber: ownColumn.number, otherColumnName: foreignKey.target.columns[position],
  }));
  return jumpFor(keyPairs, foreignKey.target, columns, row, tableOid);
}

/** The rows referencing this row: referencing columns = this row's referenced key values. */
export function incomingJump(
  foreignKey: IncomingForeignKey, columns: readonly Column[], row: readonly CellValue[], tableOid: number,
): ForeignKeyJumpResult {
  const keyPairs = foreignKey.columns.map((ownColumn, position) => ({
    ownColumnName: ownColumn.name, ownColumnNumber: ownColumn.number, otherColumnName: foreignKey.source.columns[position],
  }));
  return jumpFor(keyPairs, foreignKey.source, columns, row, tableOid);
}

/** Outgoing keys that include the given result column. */
export function outgoingKeysOfColumn(foreignKeys: ForeignKeys | undefined, column: Column | undefined): OutgoingForeignKey[] {
  if (!foreignKeys || column?.sourceColumnNumber === undefined) return [];
  const columnNumber = column.sourceColumnNumber;
  return foreignKeys.outgoing.filter((foreignKey) => foreignKey.columns.some((keyColumn) => keyColumn.number === columnNumber));
}

/** `schema.table.column` or `schema.table.(a, b)`: how "Rows referencing this" names an incoming key. */
export function describeIncomingForeignKey(foreignKey: IncomingForeignKey): string {
  const { schema, table, columns } = foreignKey.source;
  const columnText = columns.length === 1 ? columns[0] : `(${columns.join(", ")})`;
  return `${schema}.${table}.${columnText}`;
}
