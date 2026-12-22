export type SortDirection = "asc" | "desc";

/** One ORDER BY key: a 0-based column index (rendered as a 1-based position in SQL). */
export interface SortKey {
  columnIndex: number;
  direction: SortDirection;
}

function nextDirection(currentDirection: SortDirection | undefined): SortDirection | undefined {
  if (currentDirection === undefined) return "asc";
  return currentDirection === "asc" ? "desc" : undefined;
}

/**
 * Header click: ascending → descending → none for that column.
 * Plain click replaces the whole sort with that column; shift+click adds/cycles it as an extra key.
 */
export function nextSortKeys(
  currentKeys: readonly SortKey[], columnIndex: number, additive: boolean,
): SortKey[] {
  const existingKey = currentKeys.find((sortKey) => sortKey.columnIndex === columnIndex);
  const newDirection = nextDirection(existingKey?.direction);
  if (!additive) {
    return newDirection ? [{ columnIndex, direction: newDirection }] : [];
  }
  if (!existingKey) return [...currentKeys, { columnIndex, direction: "asc" }];
  if (!newDirection) return currentKeys.filter((sortKey) => sortKey.columnIndex !== columnIndex);
  return currentKeys.map((sortKey) => (sortKey.columnIndex === columnIndex ? { columnIndex, direction: newDirection } : sortKey));
}
