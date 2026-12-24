import { History, RefreshCw, Square } from "lucide-preact";
import { showDefinition } from "../state/explorer";
import { cancelRunning, runTableTab } from "../state/runner";
import { findProfile, historyOpen, runtimeFor, type EditorTab, type ResultTab } from "../state/store";
import { EditButtons, ExportButton } from "./EditToolbar";
import type { GridSelection } from "./gridSelection";
import { GridSettingsMenu } from "./GridSettingsMenu";
import { ViewQueryButton } from "./ResultQueryDialog";

interface TableToolbarProps {
  editorTab: EditorTab;
  /** Undefined until the table was loaded (after a restart, before "Load"). */
  resultTab: ResultTab | undefined;
  selection: GridSelection | null;
}

/**
 * DataGrip-style icon strip above a table tab's bars: reload, history, stop | + − | ↶ ↑ | TX badge | DDL | … view query, export, ⚙.
 * (The row count and timing live in the pill at the bottom of the grid.)
 */
export function TableToolbar({ editorTab, resultTab, selection }: TableToolbarProps) {
  const isRunning = runtimeFor(editorTab.id).runningQueryId.value !== null;
  const isEditable = resultTab?.editTarget.value?.editable === true && (resultTab.columns.value.length > 0);
  const tableSpec = editorTab.table;
  return (
    <div class="flex h-7 shrink-0 items-center gap-0.5 border-b border-grid-line bg-grid-bg px-2" data-testid="table-toolbar">
      <button
        class="grid-tool" data-testid="table-refresh" aria-label="Refresh" disabled={isRunning} title="Reload (re-run the query)"
        onClick={() => void runTableTab(editorTab)}
      >
        <RefreshCw size={14} class="text-success" />
      </button>
      <button
        class={`grid-tool ${historyOpen.value ? "!bg-bg-3" : ""}`} data-testid="table-history" aria-label="History" title="Query history"
        onClick={() => { historyOpen.value = !historyOpen.value; }}
      >
        <History size={14} />
      </button>
      <button
        class="grid-tool" data-testid="table-cancel" aria-label="Cancel" disabled={!isRunning}
        onClick={() => void cancelRunning(editorTab)} title="Cancel"
      >
        <Square size={13} class="text-danger" />
      </button>
      {resultTab && isEditable && (
        <>
          <span class="mx-1 h-4 border-l border-grid-line" />
          <EditButtons editorTab={editorTab} resultTab={resultTab} selection={selection} disabled={isRunning} />
        </>
      )}
      {runtimeFor(editorTab.id).inTransaction.value && (
        <span
          class="ml-1 rounded bg-warning/20 px-1.5 py-0.5 text-[11px] font-semibold text-warning"
          title="Open transaction — COMMIT or ROLLBACK"
          data-testid="tx-badge"
        >
          TX
        </span>
      )}
      {tableSpec && findProfile(editorTab.profileId)?.kind !== "s3" && (
        <button
          class="ml-1 rounded px-1.5 py-0.5 text-[12px] text-fg-muted hover:bg-bg-3 hover:text-fg" data-testid="table-ddl" title="Show DDL"
          onClick={() => void showDefinition({
            profileId: editorTab.profileId, database: editorTab.database, schema: tableSpec.schema,
            kind: tableSpec.objectKind, name: tableSpec.name,
          })}
        >
          DDL
        </button>
      )}
      <span class="flex-1" />
      {resultTab && <ViewQueryButton editorTab={editorTab} resultTab={resultTab} />}
      {resultTab && resultTab.columns.value.length > 0 && (
        <ExportButton editorTab={editorTab} resultTab={resultTab} disabled={isRunning} testId="table-export" />
      )}
      <GridSettingsMenu />
    </div>
  );
}
