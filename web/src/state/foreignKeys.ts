import { signal } from "@preact/signals";
import { fetchForeignKeys } from "../api";
import type { ForeignKeys } from "../types";
import { findProfile, type EditorTab, type ResultTab } from "./store";

const KEY_SEPARATOR = "\u001f";

function cacheKey(profileId: string, database: string, tableOid: number): string {
  return [profileId, database, tableOid].join(KEY_SEPARATOR);
}

/** Foreign keys by (profile, database, table OID); the grid reads it to show link arrows. */
export const foreignKeysByTable = signal<Readonly<Record<string, ForeignKeys>>>({});
const inFlight = new Set<string>();

export function foreignKeysFor(profileId: string, database: string, tableOid: number | undefined): ForeignKeys | undefined {
  return tableOid === undefined ? undefined : foreignKeysByTable.value[cacheKey(profileId, database, tableOid)];
}

/**
 * Fetches the foreign keys of every distinct source table in a finished Postgres result, once each.
 * The server reads them on its own metadata connection (never the tab's session); failures are ignored
 * (the result simply has no link arrows) and retried by the next result.
 */
export function loadForeignKeysForResult(editorTab: EditorTab, resultTab: ResultTab): void {
  if (findProfile(editorTab.profileId)?.kind !== "postgres") return;
  const tableOids = new Set<number>();
  for (const column of resultTab.columns.peek()) {
    if (column.sourceTableOid !== undefined && column.sourceTableOid > 0) tableOids.add(column.sourceTableOid);
  }
  for (const tableOid of tableOids) {
    const key = cacheKey(editorTab.profileId, editorTab.database, tableOid);
    if (key in foreignKeysByTable.peek() || inFlight.has(key)) continue;
    inFlight.add(key);
    fetchForeignKeys(editorTab.profileId, editorTab.database, tableOid)
      .then((foreignKeys) => { foreignKeysByTable.value = { ...foreignKeysByTable.peek(), [key]: foreignKeys }; })
      .catch(() => undefined)
      .finally(() => inFlight.delete(key));
  }
}

/** The explorer refreshed a database (or a whole connection): the server dropped its copy, so does the UI. */
export function forgetForeignKeys(profileId: string, database?: string): void {
  const prefix = database === undefined ? `${profileId}${KEY_SEPARATOR}` : `${profileId}${KEY_SEPARATOR}${database}${KEY_SEPARATOR}`;
  const remaining: Record<string, ForeignKeys> = {};
  for (const [key, foreignKeys] of Object.entries(foreignKeysByTable.peek())) {
    if (!key.startsWith(prefix)) remaining[key] = foreignKeys;
  }
  foreignKeysByTable.value = remaining;
}
