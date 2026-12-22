import type { EditTarget } from "../types";

export type ColumnKind = "primary" | "foreign" | "plain";

/** Header icon of a column: primary key (from the edit target), else outgoing foreign key, else plain. */
export function columnKindOf(editTarget: EditTarget | null, columnIndex: number, outgoingKeyCount: number): ColumnKind {
  const tableColumnName = editTarget?.columnNames?.[columnIndex];
  if (tableColumnName !== undefined && editTarget?.keyColumns?.includes(tableColumnName)) return "primary";
  return outgoingKeyCount > 0 ? "foreign" : "plain";
}
