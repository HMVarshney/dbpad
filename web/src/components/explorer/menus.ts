import { connectionForm, deleteConnection } from "../../state/profiles";
import { consolePicker, renameConsoleDialog } from "../../state/consoleDialogs";
import { deleteSavedConsole } from "../../state/consoles";
import {
  canOpenAsTable, copyConnectionUrl, copyText, filePathInSql, fileUrl, insertTextAtCursor, openFileTable, queryFile, databaseSelections, deleteRedisKey, openRedisKey, insertNameAtCursor, knownDatabaseInfos, openConnectionTab, openConsoleFromList, openDatabasePicker, openObjectInNewTab,
  openQueryTabHere, quotedNameOf, refreshConnection, refreshNode, showDefinition, type ExplorerObjectTarget,
} from "../../state/explorer";
import { openFilePreview } from "../../state/filePreview";
import { activityDialog, exportDumpDialog, restoreDialog, toolsDialog } from "../../state/dumpDialogs";
import { findProfile } from "../../state/store";
import type { ConsoleInfo, FileEntry, Profile } from "../../types";
import type { ContextMenuItem } from "./ContextMenu";
import { newTabDatabase } from "./databaseSelection";
import type { ExplorerRow } from "./flatten";

const DUMPABLE_KINDS = new Set(["table", "partitioned_table", "partition", "view", "materialized_view", "foreign_table"]);

function isPostgres(profileId: string): boolean {
  return findProfile(profileId)?.kind === "postgres";
}

/** Context menu of a table/view/routine/..., from the tree or from a search hit. */
export function objectMenuItems(target: ExplorerObjectTarget): ContextMenuItem[] {
  const items: ContextMenuItem[] = [
    { label: "Open table", disabled: !canOpenAsTable(target), onSelect: () => openObjectInNewTab(target) },
    { label: "Show DDL", onSelect: () => { void showDefinition(target); } },
    { label: "Copy name", separatorBefore: true, onSelect: () => { void copyText(target.name); } },
    { label: "Copy qualified name", onSelect: () => { void copyText(quotedNameOf(target)); } },
    { label: "Insert name at cursor", onSelect: () => insertNameAtCursor(target) },
  ];
  if (isPostgres(target.profileId) && DUMPABLE_KINDS.has(target.kind)) {
    items.push({
      label: "Export with pg_dump…", separatorBefore: true,
      onSelect: () => {
        exportDumpDialog.value = {
          profileId: target.profileId, database: target.database,
          scope: { kind: "tables", tables: [{ schema: target.schema, name: target.name }] },
        };
      },
    });
  }
  return items;
}

/** Context menu of a Redis key (tree row or search result). */
export function redisKeyMenuItems(target: { profileId: string; database: string; key: string; type: string }): ContextMenuItem[] {
  const readOnly = findProfile(target.profileId)?.readOnly === true;
  return [
    { label: "Open", onSelect: () => openRedisKey(target.profileId, target.database, target.key) },
    { label: "Copy key name", onSelect: () => { void copyText(target.key); } },
    {
      label: "Delete key…", separatorBefore: true, disabled: readOnly, title: readOnly ? "This connection is read-only" : undefined,
      onSelect: () => { void deleteRedisKey(target); },
    },
  ];
}

/** Context menu of an S3 folder or file. */
export function fileMenuItems(profileId: string, entry: FileEntry): ContextMenuItem[] {
  const openItems: ContextMenuItem[] = [];
  if (entry.folder || entry.view === "table") {
    openItems.push(
      {
        label: entry.folder ? "Open as one table" : "Open",
        title: entry.folder ? "Every table file in this folder, read as one table (one format: Parquet, else CSV, TSV, JSON)" : undefined,
        onSelect: () => openFileTable(profileId, entry.path),
      },
      { label: "Query in a new console", onSelect: () => queryFile(profileId, entry.path) },
    );
  }
  if (!entry.folder) {
    // on a table file this is the way out when it cannot be parsed
    openItems.push({ label: entry.view === "image" ? "View image" : "View as text", onSelect: () => { void openFilePreview(profileId, entry.path); } });
  }
  return [
    ...openItems,
    { label: "Copy path", separatorBefore: true, onSelect: () => { void copyText(entry.path); } },
    { label: "Copy s3:// address", onSelect: () => { void copyText(fileUrl(profileId, entry.path)); } },
    { label: "Insert path at cursor", onSelect: () => insertTextAtCursor(filePathInSql(entry.path)) },
  ];
}

export function databaseOrSchemaMenuItems(row: Extract<ExplorerRow, { type: "database" | "schema" }>): ContextMenuItem[] {
  if (findProfile(row.profileId)?.kind === "redis") {
    return [
      { label: "Refresh", onSelect: () => { void refreshNode(row); } },
      { label: "New Redis console", onSelect: () => openQueryTabHere(row.profileId, row.database) },
    ];
  }
  const items: ContextMenuItem[] = [
    { label: "New query tab here", onSelect: () => openQueryTabHere(row.profileId, row.database) },
  ];
  if (isPostgres(row.profileId)) {
    if (row.type === "database") {
      items.push({
        label: "Restore from dump…", separatorBefore: true,
        onSelect: () => { restoreDialog.value = { profileId: row.profileId, database: row.database }; },
      });
    }
    items.push({
      label: "Export with pg_dump…", separatorBefore: row.type === "schema",
      onSelect: () => {
        exportDumpDialog.value = {
          profileId: row.profileId, database: row.database,
          scope: row.type === "schema" ? { kind: "schema", schema: row.schema } : { kind: "database" },
        };
      },
    });
  }
  items.push({ label: "Refresh", separatorBefore: true, onSelect: () => { void refreshNode(row); } });
  return items;
}

/** Context menu of a saved console in the Consoles group. */
export function consoleMenuItems(profileId: string, savedConsole: ConsoleInfo): ContextMenuItem[] {
  return [
    { label: "Open", onSelect: () => { void openConsoleFromList(profileId, savedConsole); } },
    { label: "Rename…", onSelect: () => { renameConsoleDialog.value = { profileId, console: savedConsole }; } },
    { label: "Delete", separatorBefore: true, onSelect: () => { void deleteSavedConsole(profileId, savedConsole); } },
  ];
}

export function connectionMenuItems(profile: Profile): ContextMenuItem[] {
  const isShared = profile.origin === "shared";
  const isRedis = profile.kind === "redis";
  // an S3 connection has no databases to choose and no server that lists running queries
  const isPlain = isRedis || profile.kind === "s3";
  const items: ContextMenuItem[] = [
    { label: isRedis ? "New Redis console" : "New query tab", onSelect: () => { void openConnectionTab(profile); } },
    { label: "Open console list…", onSelect: () => { consolePicker.value = { profileId: profile.id }; } },
    ...(profile.kind === "s3" ? [{ label: "Open as one table", title: "Every table file of the connection's folder, read as one table (one format: Parquet, else CSV, TSV, JSON)", onSelect: () => openFileTable(profile.id, "") }] : []),
    ...(isPlain ? [] : [{ label: "Choose databases…", onSelect: () => openDatabasePicker(profile.id) }]),
    { label: isPlain ? "Refresh" : "Refresh all", onSelect: () => { void refreshConnection(profile.id); } },
    ...(isPlain ? [] : [{ label: "Running queries…", separatorBefore: true, onSelect: () => { activityDialog.value = { profileId: profile.id }; } }]),
  ];
  if (profile.kind === "postgres") {
    items.push({
      label: "Restore from dump…", separatorBefore: true,
      onSelect: () => {
        // target = the picked database: the default one if selected, else the first selected
        const database = newTabDatabase(knownDatabaseInfos(profile.id), databaseSelections.value[profile.id]) ?? profile.database;
        restoreDialog.value = { profileId: profile.id, database };
      },
    });
    items.push({ label: "Postgres tools…", onSelect: () => { toolsDialog.value = true; } });
  }
  items.push({ label: "Copy URL", separatorBefore: true, onSelect: () => { void copyConnectionUrl(profile, false); } });
  if (profile.hasPassword) items.push({ label: "Copy URL with password", onSelect: () => { void copyConnectionUrl(profile, true); } });
  items.push(isShared
    ? { label: "View", separatorBefore: true, onSelect: () => { connectionForm.value = { profile }; } }
    : { label: "Edit", separatorBefore: true, onSelect: () => { connectionForm.value = { profile }; } });
  if (!isShared) {
    items.push({ label: "Duplicate", onSelect: () => { connectionForm.value = { duplicateOf: profile }; } });
    items.push({ label: "Delete", onSelect: () => { void deleteConnection(profile); } });
  }
  return items;
}
