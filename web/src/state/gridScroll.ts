/**
 * Keeps a result grid's scroll position across re-queries. Sort, ORDER BY, WHERE, column filters, reload and
 * "Fetch more" replace the result tab with a new one (new id, so the grid remounts); the runner carries the old
 * tab's position over to the new id and the grid restores it once enough rows have streamed in.
 */
export interface GridScrollPosition {
  top: number;
  left: number;
}

const scrollPositionByResultId = new Map<string, GridScrollPosition>();
const pendingRestoreByResultId = new Map<string, GridScrollPosition>();

export function rememberGridScroll(resultId: string, position: GridScrollPosition): void {
  scrollPositionByResultId.set(resultId, position);
}

/** Called by the runner when `replacementResultId` replaces `replacedResultId`. */
export function carryGridScroll(replacedResultId: string, replacementResultId: string): void {
  const replacedPosition = scrollPositionByResultId.get(replacedResultId);
  scrollPositionByResultId.delete(replacedResultId);
  if (replacedPosition && (replacedPosition.top > 0 || replacedPosition.left > 0)) {
    pendingRestoreByResultId.set(replacementResultId, replacedPosition);
  }
}

export function pendingGridScroll(resultId: string): GridScrollPosition | undefined {
  return pendingRestoreByResultId.get(resultId);
}

export function clearPendingGridScroll(resultId: string): void {
  pendingRestoreByResultId.delete(resultId);
}

export function forgetGridScroll(resultId: string): void {
  scrollPositionByResultId.delete(resultId);
  pendingRestoreByResultId.delete(resultId);
}
