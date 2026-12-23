import { modifierLabel } from "../platform";
import { ArrowUp, Ban, Download, Minus, Plus, Undo2 } from "lucide-preact";
import { emptyPendingEdits, pendingChangeCount, withNewRow, withRowsDeleted } from "../state/edits";
import { openExportData } from "../state/exportData";
import type { EditorTab, ResultTab } from "../state/store";
import type { GridSelection } from "./gridSelection";
import { setSelectionToNull } from "./gridEditing";
import { GridSettingsMenu } from "./GridSettingsMenu";
import { submitPendingChanges } from "./PendingChangesBar";
import { ViewQueryButton } from "./ResultQueryDialog";

interface EditToolbarProps {
  editorTab: EditorTab;
  resultTab: ResultTab;
  selection: GridSelection | null;
  disabled: boolean;
}

/** + / − / ✓ / ↶ / Set NULL and the edit hint: icon-only DataGrip-style buttons (shared by the console and table toolbars). */
export function EditButtons({ editorTab, resultTab, selection, disabled }: EditToolbarProps) {
  const isDisabled = disabled || resultTab.editBusy.value;
  const hasPendingChanges = pendingChangeCount(resultTab.pending.value) > 0;
  const deleteSelectedRows = () => {
    if (!selection) return;
    const { firstRow, lastRow } = selection.rectangle;
    resultTab.pending.value = withRowsDeleted(resultTab.pending.peek(), resultTab.rowCount.peek(), firstRow, lastRow);
  };
  return (
    <>
      <button
        class="grid-tool" data-testid="add-row" aria-label="Add row" title="Add row" disabled={isDisabled}
        onClick={() => { resultTab.pending.value = withNewRow(resultTab.pending.peek()); }}
      >
        <Plus size={15} class="text-success" />
      </button>
      <button
        class="grid-tool" data-testid="delete-rows" aria-label="Delete rows" title="Delete selected rows"
        disabled={isDisabled || !selection} onClick={deleteSelectedRows}
      >
        <Minus size={15} class="text-danger" />
      </button>
      <span class="mx-1 h-4 border-l border-grid-line" />
      <button
        class="grid-tool" data-testid="revert-changes" aria-label="Revert" title="Revert all pending changes"
        disabled={isDisabled || !hasPendingChanges}
        onClick={() => { resultTab.pending.value = emptyPendingEdits(); resultTab.editError.value = ""; }}
      >
        <Undo2 size={14} />
      </button>
      <button
        class="grid-tool" data-testid="submit-changes" aria-label="Submit" title="Submit pending changes"
        disabled={isDisabled || !hasPendingChanges} onClick={() => submitPendingChanges(editorTab, resultTab)}
      >
        <ArrowUp size={15} class="text-success" />
      </button>
      <button
        class="grid-tool" data-testid="set-null" aria-label="Set NULL"
        disabled={isDisabled || !selection}
        title={`Set selected cells to NULL (${modifierLabel}Backspace)`}
        onClick={() => { if (selection) setSelectionToNull(resultTab, selection.rectangle); }}
      >
        <Ban size={14} />
      </button>
      {resultTab.editHint.value && <span class="ml-2 text-warning" data-testid="edit-hint">{resultTab.editHint.value}</span>}
    </>
  );
}

/** Export button (opens the export dialog for the result). */
export function ExportButton({ editorTab, resultTab, disabled, testId }: {
  editorTab: EditorTab; resultTab: ResultTab; disabled: boolean; testId: string;
}) {
  return (
    <button
      class="grid-tool" data-testid={testId} aria-label="Export data…" disabled={disabled}
      title="Export data… (CSV, JSON, SQL …)" onClick={() => openExportData(editorTab, resultTab)}
    >
      <Download size={14} />
    </button>
  );
}

/** The slim icon toolbar above a console's result grid: paging text, edit buttons (editable results), view query, export, ⚙. */
export function ResultToolbar({ editorTab, resultTab, selection, disabled, isEditable }: EditToolbarProps & { isEditable: boolean }) {
  return (
    <div
      class="flex h-8 shrink-0 items-center gap-0.5 border-b border-grid-line bg-bg-1 px-2"
      data-testid={isEditable ? "edit-toolbar" : "grid-toolbar"}
    >
      {isEditable && <EditButtons editorTab={editorTab} resultTab={resultTab} selection={selection} disabled={disabled} />}
      {isEditable && <span class="mx-1 h-4 border-l border-grid-line" />}
      <span class="flex-1" />
      <ViewQueryButton editorTab={editorTab} resultTab={resultTab} />
      <ExportButton editorTab={editorTab} resultTab={resultTab} disabled={disabled} testId="export-data" />
      <GridSettingsMenu />
    </div>
  );
}
