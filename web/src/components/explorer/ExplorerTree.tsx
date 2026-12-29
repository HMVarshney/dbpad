import { useEffect, useRef, useState } from "preact/hooks";
import { ChevronDown, ChevronRight, Copy, Eye, File, FileText, Image as ImageIcon, KeyRound, Lock, Pencil, RefreshCw, SquareTerminal, Table2, Trash2 } from "lucide-preact";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  collapseRow, expandRow, explorerRows, loadMoreFiles, loadMoreRedisKeys, openConnectionTab, openFileTable, openConsoleFromList, openDatabasePicker, openObjectInNewTab,
  openRedisKey, reloadTarget, scrollRequest, selectedKey, selectRow,
  showDefinition, targetFromRow, toggleRow, refreshNode,
} from "../../state/explorer";
import { renameConsoleDialog } from "../../state/consoleDialogs";
import { connectionForm, deleteConnection } from "../../state/profiles";
import { openFilePreview } from "../../state/filePreview";
import { findProfile, profileColor } from "../../state/store";
import type { FileView, Profile } from "../../types";
import { showContextMenu } from "./ContextMenu";
import { compactCount, formatAge, formatBytes } from "./format";
import { DatabaseIcon, KindIcon, SchemaIcon } from "./KindIcon";
import type { ExplorerRow, ReloadTarget } from "./flatten";
import { isSelectable } from "./quoting";
import { connectionMenuItems, consoleMenuItems, databaseOrSchemaMenuItems, fileMenuItems, objectMenuItems, redisKeyMenuItems } from "./menus";
import { RedisKeyBadge } from "./RedisKeyBadge";
import { formatTtlCompact } from "../redis/redisValues";
import { EngineTile } from "../EngineTile";

export const TREE_ROW_HEIGHT = 28;
const INDENT_PX = 12;

type ObjectRow = Extract<ExplorerRow, { type: "object" }>;

/** Enter / double-click on a row. */
function openRow(row: ExplorerRow): void {
  if (row.type === "connection") {
    const profile = findProfile(row.profileId);
    if (profile) void openConnectionTab(profile);
  } else if (row.type === "object") {
    if (isSelectable(row.object.kind)) openObjectInNewTab(targetFromRow(row));
    else void showDefinition(targetFromRow(row));
  } else if (row.type === "console") {
    void openConsoleFromList(row.profileId, row.console);
  } else if (row.type === "redisKey") {
    openRedisKey(row.profileId, row.database, row.keyInfo.key);
  } else if (row.type === "redisMore") {
    void loadMoreRedisKeys(row.profileId, row.database);
  } else if (row.type === "fileMore") {
    void loadMoreFiles(row.profileId, row.folder);
  } else if (row.type === "file" && !row.entry.folder) {
    if (row.entry.view === "table") openFileTable(row.profileId, row.entry.path);
    else void openFilePreview(row.profileId, row.entry.path);
  } else {
    toggleRow(row);
  }
}

function FileIcon({ view }: { view?: FileView }) {
  if (view === "table") return <Table2 size={13} class="shrink-0 text-hue-blue" />;
  if (view === "text") return <FileText size={13} class="shrink-0 text-fg-muted" />;
  if (view === "image") return <ImageIcon size={13} class="shrink-0 text-fg-muted" />;
  return <File size={13} class="shrink-0 text-fg-muted" />;
}

function ConnectionRowContent(
  { profile, databaseCount, onSetPassword }: {
    profile: Profile; databaseCount?: { shown: number; total: number }; onSetPassword: (profile: Profile) => void;
  },
) {
  const isShared = profile.origin === "shared";
  const stop = (clickEvent: MouseEvent, action: () => void) => { clickEvent.stopPropagation(); action(); };
  return (
    <>
      <EngineTile profile={profile} />
      <span class="truncate font-medium">{profile.name}</span>
      {databaseCount && (
        <button
          class="shrink-0 text-[11px] text-fg-muted hover:text-fg hover:underline" data-testid="database-count"
          title="Choose which databases are shown" aria-label={`Choose databases of ${profile.name}`}
          onClick={(clickEvent) => stop(clickEvent, () => openDatabasePicker(profile.id))}
        >{`${databaseCount.shown} of ${databaseCount.total}`}</button>
      )}
      {isShared && (
        <span class="rounded bg-bg-3 px-1 text-[10px] text-fg-muted" title="Team connection (read-only settings)">team</span>
      )}
      {profile.prod && (
        <span class="rounded bg-dangerSolid px-1 text-[10px] font-semibold uppercase text-white">prod</span>
      )}
      {profile.readOnly && <Lock size={11} class="shrink-0 text-fg-muted" aria-label="read-only" />}
      <span class="ml-auto flex shrink-0 items-center">
        <span class="hidden items-center group-hover:flex">
          <button
            class="btn !p-0.5" title="New query" aria-label={`New query on ${profile.name}`}
            onClick={(clickEvent) => stop(clickEvent, () => { void openConnectionTab(profile); })}
          ><SquareTerminal size={12} /></button>
          {isShared ? (
            <button
              class="btn !p-0.5" title="View" aria-label={`View ${profile.name}`}
              onClick={(clickEvent) => stop(clickEvent, () => { connectionForm.value = { profile }; })}
            ><Eye size={12} /></button>
          ) : (
            <>
              <button
                class="btn !p-0.5" title="Edit" aria-label={`Edit ${profile.name}`}
                onClick={(clickEvent) => stop(clickEvent, () => { connectionForm.value = { profile }; })}
              ><Pencil size={12} /></button>
              <button
                class="btn !p-0.5" title="Duplicate" aria-label={`Duplicate ${profile.name}`}
                onClick={(clickEvent) => stop(clickEvent, () => { connectionForm.value = { duplicateOf: profile }; })}
              ><Copy size={12} /></button>
              <button
                class="btn !p-0.5 hover:text-danger" title="Delete" aria-label={`Delete ${profile.name}`}
                onClick={(clickEvent) => stop(clickEvent, () => { void deleteConnection(profile); })}
              ><Trash2 size={12} /></button>
            </>
          )}
        </span>
        {!profile.hasPassword && profile.kind !== "redis" && profile.kind !== "s3" && (
          <button
            class="btn !p-0.5 text-warning" title="Set password" aria-label={`Set password for ${profile.name}`}
            onClick={(clickEvent) => stop(clickEvent, () => onSetPassword(profile))}
          ><KeyRound size={12} /></button>
        )}
      </span>
    </>
  );
}

function Muted({ children, title }: { children: string; title?: string }) {
  return <span class="shrink-0 text-[11px] text-fg-muted" title={title}>{children}</span>;
}

function objectLabel(row: ObjectRow) {
  const { object } = row;
  const isRoutine = object.arguments !== undefined;
  return (
    <>
      <span class="truncate">{object.name}</span>
      {isRoutine && <span class="truncate text-fg-muted">({object.arguments})</span>}
    </>
  );
}

function rowTitle(row: ExplorerRow): string | undefined {
  if (row.type === "object") {
    const { object } = row;
    const lines = [object.name + (object.arguments !== undefined ? `(${object.arguments})` : "")];
    if (object.returns) lines.push(`returns ${object.returns}`);
    if (object.engine) lines.push(object.engine);
    if (object.comment) lines.push(object.comment);
    return lines.join("\n");
  }
  if (row.type === "schema") return row.comment;
  if (row.type === "file") {
    if (row.entry.folder) return row.entry.path;
    return [row.entry.path, formatBytes(row.entry.size), row.entry.modifiedAt ? `changed ${formatAge(row.entry.modifiedAt)}` : ""].filter(Boolean).join("\n");
  }
  if (row.type === "redisKey") {
    const ttlText = row.keyInfo.ttlMs >= 0 ? ` · expires in ${formatTtlCompact(row.keyInfo.ttlMs)}` : "";
    return `${row.keyInfo.key}\n${row.keyInfo.type}${ttlText}`;
  }
  if (row.type === "column") {
    const { column } = row;
    return [`${column.name} ${column.type}${column.nullable ? "" : " not null"}`,
      column.default ? `default ${column.default}` : "", column.comment ?? ""].filter(Boolean).join("\n");
  }
  if (row.type === "detail") return `${row.label}: ${row.value}`;
  return undefined;
}

function RowContent({ row, onSetPassword }: { row: ExplorerRow; onSetPassword: (profile: Profile) => void }) {
  switch (row.type) {
    case "section":
      return (
        <>
          <span class="truncate text-[12px] font-semibold text-fg-muted">{row.label}</span>
          <Muted>{String(row.count)}</Muted>
        </>
      );
    case "connection": {
      const profile = findProfile(row.profileId);
      return profile ? <ConnectionRowContent profile={profile} databaseCount={row.databaseCount} onSetPassword={onSetPassword} /> : null;
    }
    case "database":
      return (
        <>
          <DatabaseIcon />
          <span class={`truncate ${row.isDefault ? "font-medium" : ""}`}>{row.displayName ?? row.database}</span>
          {row.redisKeyCount !== undefined && (
            <Muted>{`${row.redisKeyCount.toLocaleString("en-US")} ${row.redisKeyCount === 1 ? "key" : "keys"}`}</Muted>
          )}
          {row.cachedAt && <Muted title={`listing read from the server ${row.cachedAt}`}>{`cached ${formatAge(row.cachedAt)}`}</Muted>}
          <button
            class="btn ml-auto hidden !p-0.5 group-hover:inline-flex" title="Refresh" aria-label={`Refresh ${row.database}`}
            onClick={(clickEvent) => { clickEvent.stopPropagation(); void refreshNode(row); }}
          ><RefreshCw size={11} /></button>
        </>
      );
    case "schema":
      return (
        <>
          <SchemaIcon />
          <span class="truncate">{row.schema}</span>
          {row.total !== undefined && <Muted>{row.total.toLocaleString("en-US")}</Muted>}
          {row.cachedAt && <Muted title={`listing read from the server ${row.cachedAt}`}>{`cached ${formatAge(row.cachedAt)}`}</Muted>}
          <button
            class="btn ml-auto hidden !p-0.5 group-hover:inline-flex" title="Refresh" aria-label={`Refresh ${row.schema}`}
            onClick={(clickEvent) => { clickEvent.stopPropagation(); void refreshNode(row); }}
          ><RefreshCw size={11} /></button>
        </>
      );
    case "file":
      if (row.entry.folder) {
        return (
          <>
            <SchemaIcon />
            <span class="truncate">{row.entry.name}</span>
            <button
              class="btn ml-auto hidden !p-0.5 group-hover:inline-flex" title="Open the table files in this folder as one table"
              aria-label={`Open ${row.entry.name} as one table`} data-testid="open-folder-table"
              onClick={(clickEvent) => { clickEvent.stopPropagation(); openFileTable(row.profileId, row.entry.path); }}
            ><Table2 size={12} /></button>
          </>
        );
      }
      return (
        <>
          <FileIcon view={row.entry.view} />
          <span class={`truncate ${row.entry.view ? "" : "text-fg-muted"}`}>{row.entry.name}</span>
          {row.entry.archived && (
            <span class="shrink-0 rounded bg-bg-3 px-1 text-[10px] text-fg-muted" title="In Glacier: it has to be restored in AWS before it can be read">archived</span>
          )}
          <span class="ml-auto shrink-0 pl-2 text-[11px] text-fg-muted">{formatBytes(row.entry.size)}</span>
        </>
      );
    case "fileMore":
      if (row.status === "error") {
        return (
          <>
            <span class="truncate text-danger" title={row.message}>{row.message}</span>
            <button
              class="shrink-0 text-link hover:underline" data-testid="retry-link"
              onClick={(clickEvent) => { clickEvent.stopPropagation(); void loadMoreFiles(row.profileId, row.folder); }}
            >retry</button>
          </>
        );
      }
      return (
        <span class="truncate text-link" data-testid="files-load-more">
          {row.status === "loading" ? "Loading…" : `Load more… (${row.loadedCount.toLocaleString("en-US")} loaded)`}
        </span>
      );
    case "redisFolder":
      return (
        <>
          <SchemaIcon />
          <span class="truncate">{row.name === "" ? "(empty)" : row.name}</span>
          <Muted>{row.keyCount.toLocaleString("en-US")}</Muted>
        </>
      );
    case "redisKey":
      return (
        <>
          <RedisKeyBadge keyType={row.keyInfo.type} />
          <span class="truncate">{row.name === "" ? "(empty)" : row.name}</span>
          {row.keyInfo.ttlMs >= 0 && (
            <span class="ml-auto shrink-0 pl-2 text-[11px] text-fg-muted" data-testid="redis-key-ttl" title={`expires in ${formatTtlCompact(row.keyInfo.ttlMs)}`}>
              {formatTtlCompact(row.keyInfo.ttlMs)}
            </span>
          )}
        </>
      );
    case "redisMore":
      if (row.status === "error") {
        return (
          <>
            <span class="truncate text-danger" title={row.message}>{row.message}</span>
            <button
              class="shrink-0 text-link hover:underline" data-testid="retry-link"
              onClick={(clickEvent) => { clickEvent.stopPropagation(); void loadMoreRedisKeys(row.profileId, row.database); }}
            >retry</button>
          </>
        );
      }
      return (
        <span class="truncate text-link" data-testid="redis-load-more">
          {row.status === "loading" ? "Loading…"
            : `Load more… (${row.loadedCount.toLocaleString("en-US")}${row.totalCount !== undefined ? ` of ${row.totalCount.toLocaleString("en-US")}` : ""} loaded)`}
        </span>
      );
    case "group":
      return (
        <>
          <KindIcon kind={row.kind} />
          <span class="truncate">{row.label}</span>
          <Muted>{row.count.toLocaleString("en-US")}</Muted>
        </>
      );
    case "object":
      return (
        <>
          <KindIcon kind={row.object.kind} />
          {objectLabel(row)}
          {row.object.estimatedRows !== undefined && row.object.estimatedRows > 0 && (
            <span class="ml-auto shrink-0 pl-2 text-[11px] text-fg-muted" title={`≈ ${row.object.estimatedRows.toLocaleString("en-US")} rows`}>
              {compactCount(row.object.estimatedRows)}
            </span>
          )}
        </>
      );
    case "column":
      return (
        <>
          {row.column.isPrimaryKey || row.column.isSortingKey
            ? <KeyRound size={12} class="shrink-0 text-hue-amber" aria-label="key" />
            : <span class="inline-block w-3 shrink-0" />}
          <span class="truncate">{row.column.name}</span>
          <span class="ml-auto shrink-0 truncate pl-2 text-[11px] text-fg-muted">{row.column.type}</span>
        </>
      );
    case "consoles": {
      const profile = findProfile(row.profileId);
      const dotColor = profileColor(profile);
      return (
        <>
          <span class="h-2 w-2 shrink-0 rounded-full bg-fg-muted/60" style={{ backgroundColor: dotColor }} />
          <span class="truncate" style={{ color: dotColor }}>{profile?.name ?? row.profileId}</span>
          {row.count !== undefined && <Muted>{String(row.count)}</Muted>}
        </>
      );
    }
    case "console":
      return (
        <>
          <FileText size={13} class="shrink-0 text-fg-muted" />
          <span class="truncate" data-testid="console-name">{row.console.name}</span>
          {row.console.database && <Muted>{row.console.database}</Muted>}
          <span class="ml-auto shrink-0 pl-2 text-[11px] text-fg-muted group-hover:hidden" title={row.console.modifiedAt}>{formatAge(row.console.modifiedAt)}</span>
          <button
            class="btn ml-auto hidden !p-0.5 group-hover:inline-flex" title="Rename (F2)" aria-label="Rename console" data-testid="console-rename"
            onClick={(clickEvent) => { clickEvent.stopPropagation(); renameConsoleDialog.value = { profileId: row.profileId, console: row.console }; }}
          >
            <Pencil size={12} />
          </button>
        </>
      );
    case "subgroup":
      return (<><span class="truncate text-fg-muted">{row.label}</span><Muted>{String(row.count)}</Muted></>);
    case "detail":
      return (
        <>
          <span class="shrink-0 text-fg-muted">{row.label}</span>
          <span class="truncate font-mono text-[11px] text-fg-muted/80">{row.value}</span>
        </>
      );
    case "status":
      if (row.statusKind === "error") {
        return (
          <>
            <span class="truncate text-danger" title={row.message}>{row.message}</span>
            {row.reload && (
              <button
                class="shrink-0 text-link hover:underline" data-testid="retry-link"
                onClick={(clickEvent) => { clickEvent.stopPropagation(); if (row.reload) void reloadTarget(row.reload); }}
              >retry</button>
            )}
          </>
        );
      }
      return (
        <>
          <span class="truncate text-fg-muted">{row.message}</span>
          {row.reload && <LoadAllLink key={row.key} reload={row.reload} />}
        </>
      );
  }
}

function LoadAllLink({ reload }: { reload: ReloadTarget }) {
  const [loading, setLoading] = useState(false);
  return (
    <button
      class="shrink-0 text-link hover:underline disabled:text-fg-muted" data-testid="load-all" disabled={loading}
      onClick={(clickEvent) => {
        clickEvent.stopPropagation();
        setLoading(true);
        void reloadTarget(reload).finally(() => setLoading(false));
      }}
    >{loading ? "loading…" : "Load all"}</button>
  );
}

function rowLabelForTest(row: ExplorerRow): string {
  switch (row.type) {
    case "section": return row.label;
    case "connection": return findProfile(row.profileId)?.name ?? "";
    case "database": return row.displayName ?? row.database;
    case "redisFolder": return row.prefix;
    case "redisKey": return row.keyInfo.key;
    case "redisMore": return "Load more";
    case "file": return row.entry.path;
    case "fileMore": return "Load more";
    case "schema": return row.schema;
    case "group": return row.label;
    case "object": return row.object.name;
    case "column": return row.column.name;
    case "consoles": return findProfile(row.profileId)?.name ?? row.profileId;
    case "console": return row.console.name;
    case "subgroup": return row.label;
    case "detail": return row.label;
    case "status": return row.message;
  }
}

function isExpandable(row: ExplorerRow): boolean {
  switch (row.type) {
    case "connection": case "object": case "file": return row.expandable;
    case "database": case "schema": case "group": case "subgroup": case "consoles": case "redisFolder": return true;
    default: return false;
  }
}

function isExpanded(row: ExplorerRow): boolean {
  return "expanded" in row && row.expanded;
}

/** The connections tree by default; the Consoles panel passes its own rows. */
export function ExplorerTree({ onSetPassword, rows = explorerRows.value, testId = "explorer-tree" }: {
  onSetPassword: (profile: Profile) => void; rows?: ExplorerRow[]; testId?: string;
}) {
  const currentSelectedKey = selectedKey.value;
  const request = scrollRequest.value;
  const containerRef = useRef<HTMLDivElement>(null);
  const scrollElementRef = useRef<HTMLDivElement>(null);

  const rowVirtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scrollElementRef.current,
    estimateSize: () => TREE_ROW_HEIGHT,
    overscan: 12,
  });

  useEffect(() => {
    if (!request) return;
    const targetIndex = rows.findIndex((row) => row.key === request.key);
    if (targetIndex >= 0) rowVirtualizer.scrollToIndex(targetIndex, { align: "center" });
    scrollRequest.value = null;
  }, [request]);

  const moveSelection = (targetIndex: number) => {
    const targetRow = rows[Math.max(0, Math.min(rows.length - 1, targetIndex))];
    if (!targetRow) return;
    selectRow(targetRow);
    rowVirtualizer.scrollToIndex(rows.indexOf(targetRow), { align: "auto" });
  };

  const handleKeyDown = (keyboardEvent: KeyboardEvent) => {
    if (keyboardEvent.metaKey || keyboardEvent.ctrlKey || keyboardEvent.altKey) return;
    const selectedIndex = rows.findIndex((row) => row.key === currentSelectedKey);
    const selectedRow = selectedIndex >= 0 ? rows[selectedIndex] : undefined;
    switch (keyboardEvent.key) {
      case "ArrowDown": keyboardEvent.preventDefault(); moveSelection(selectedIndex + 1); break;
      case "ArrowUp": keyboardEvent.preventDefault(); moveSelection(selectedIndex < 0 ? 0 : selectedIndex - 1); break;
      case "ArrowRight":
        if (!selectedRow) break;
        keyboardEvent.preventDefault();
        if (isExpandable(selectedRow) && !isExpanded(selectedRow)) expandRow(selectedRow);
        else if (isExpanded(selectedRow)) moveSelection(selectedIndex + 1);
        break;
      case "ArrowLeft": {
        if (!selectedRow) break;
        keyboardEvent.preventDefault();
        if (isExpanded(selectedRow)) { collapseRow(selectedRow); break; }
        for (let parentIndex = selectedIndex - 1; parentIndex >= 0; parentIndex--) {
          if (rows[parentIndex].depth < selectedRow.depth) { moveSelection(parentIndex); break; }
        }
        break;
      }
      case "Enter":
        if (!selectedRow) break;
        keyboardEvent.preventDefault();
        openRow(selectedRow);
        break;
      case "F2":
        if (selectedRow?.type !== "console") break;
        keyboardEvent.preventDefault();
        renameConsoleDialog.value = { profileId: selectedRow.profileId, console: selectedRow.console };
        break;
      default:
    }
  };

  const handleClick = (row: ExplorerRow) => {
    if (row.type === "section") { containerRef.current?.focus({ preventScroll: true }); return; }
    selectRow(row);
    containerRef.current?.focus({ preventScroll: true });
    // a connection row only gets selected on click; the chevron expands it, Enter or the context menu opens a console
    if (row.type === "connection") return;
    if (row.type === "console") {
      void openConsoleFromList(row.profileId, row.console);
    } else if (row.type === "redisMore") {
      void loadMoreRedisKeys(row.profileId, row.database);
    } else if (row.type === "fileMore") {
      void loadMoreFiles(row.profileId, row.folder);
    } else if (
      row.type !== "object" && row.type !== "column" && row.type !== "detail" && row.type !== "status" && row.type !== "redisKey"
      && !(row.type === "file" && !row.entry.folder)
    ) {
      toggleRow(row);
    }
  };

  const handleContextMenu = (mouseEvent: MouseEvent, row: ExplorerRow) => {
    if (row.type === "section") return;
    selectRow(row);
    if (row.type === "object") showContextMenu(mouseEvent, objectMenuItems(targetFromRow(row)));
    else if (row.type === "console") showContextMenu(mouseEvent, consoleMenuItems(row.profileId, row.console));
    else if (row.type === "redisKey") {
      showContextMenu(mouseEvent, redisKeyMenuItems({
        profileId: row.profileId, database: row.database, key: row.keyInfo.key, type: row.keyInfo.type,
      }));
    }
    else if (row.type === "file") showContextMenu(mouseEvent, fileMenuItems(row.profileId, row.entry));
    else if (row.type === "database" || row.type === "schema") showContextMenu(mouseEvent, databaseOrSchemaMenuItems(row));
    else if (row.type === "connection") {
      const profile = findProfile(row.profileId);
      if (profile) showContextMenu(mouseEvent, connectionMenuItems(profile));
    }
  };

  return (
    <div
      ref={containerRef}
      class="min-h-0 flex-1 outline-none"
      tabIndex={0}
      role="tree"
      data-testid={testId}
      onKeyDown={handleKeyDown}
    >
      <div ref={scrollElementRef} class="h-full overflow-auto">
        <div style={{ height: rowVirtualizer.getTotalSize(), position: "relative", minWidth: "100%" }}>
          {rowVirtualizer.getVirtualItems().map((virtualRow) => {
            const row = rows[virtualRow.index];
            if (!row) return null;
            const isSelected = row.key === currentSelectedKey;
            return (
              <div
                key={row.key}
                role="treeitem"
                aria-expanded={isExpandable(row) ? isExpanded(row) : undefined}
                aria-selected={isSelected}
                data-testid="tree-row"
                data-row-type={row.type}
                data-name={rowLabelForTest(row)}
                data-profile={row.type === "connection" ? rowLabelForTest(row) : undefined}
                data-profile-id={row.type === "connection" ? row.profileId : undefined}
                title={rowTitle(row)}
                class={`group absolute left-2 right-1 top-0 flex items-center gap-1.5 whitespace-nowrap rounded pr-2 ${
                  isSelected ? "bg-selection" : row.type === "section" ? "" : "cursor-pointer hover:bg-bg-3"
                }`}
                style={{
                  height: TREE_ROW_HEIGHT,
                  transform: `translateY(${virtualRow.start}px)`,
                  paddingLeft: 2 + row.depth * INDENT_PX,
                }}
                onClick={() => handleClick(row)}
                onDblClick={() => { if (row.type === "object" || row.type === "redisKey" || row.type === "file" && !row.entry.folder) openRow(row); }}
                onContextMenu={(mouseEvent) => handleContextMenu(mouseEvent, row)}
              >
                <span
                  class="flex h-4 w-4 shrink-0 items-center justify-center text-fg-muted hover:text-fg"
                  data-testid={isExpandable(row) ? "tree-chevron" : undefined}
                  onClick={isExpandable(row) ? (clickEvent) => { clickEvent.stopPropagation(); selectRow(row); toggleRow(row); } : undefined}
                >
                  {isExpandable(row) && (isExpanded(row) ? <ChevronDown size={12} /> : <ChevronRight size={12} />)}
                </span>
                <RowContent row={row} onSetPassword={onSetPassword} />
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
