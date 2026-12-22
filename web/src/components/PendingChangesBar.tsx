import { signal } from "@preact/signals";
import { commitPendingEdits } from "../state/editActions";
import { emptyPendingEdits, formatChangeCount, pendingChangeCount } from "../state/edits";
import { findProfile, runtimeFor, type EditorTab, type ResultTab } from "../state/store";
import { PreviewModal } from "./PreviewModal";

/** Result tab whose preview modal is open (the toolbar's ✓ and this bar's Commit share it). */
const previewOpenResultId = signal<string | null>(null);

/** The toolbar's ✓ and the bar's Commit: prod always goes through the preview modal (typed table name). */
export function submitPendingChanges(editorTab: EditorTab, resultTab: ResultTab): void {
  resultTab.editError.value = "";
  if (findProfile(editorTab.profileId)?.prod === true) previewOpenResultId.value = resultTab.id;
  else void commitPendingEdits(editorTab, resultTab);
}

/** `N changes · Preview SQL · Commit · Revert all`, shown only while there are pending edits. */
export function PendingChangesBar({ editorTab, resultTab }: { editorTab: EditorTab; resultTab: ResultTab }) {
  const previewOpen = previewOpenResultId.value === resultTab.id;
  const setPreviewOpen = (open: boolean) => { previewOpenResultId.value = open ? resultTab.id : null; };
  const changeCount = pendingChangeCount(resultTab.pending.value);
  const editError = resultTab.editError.value;
  const isBusy = resultTab.editBusy.value;
  const isStatementRunning = runtimeFor(editorTab.id).runningQueryId.value !== null;
  const isProd = findProfile(editorTab.profileId)?.prod === true;

  if (changeCount === 0 && !previewOpen) return null;

  const handleCommit = () => submitPendingChanges(editorTab, resultTab);

  return (
    <div class="shrink-0 border-t border-line bg-bg-2" data-testid="pending-bar">
      <div class="flex h-7 items-center gap-2 px-3">
        <span class="font-medium text-amber-300" data-testid="pending-count">{formatChangeCount(changeCount)}</span>
        <span class="text-fg-muted">·</span>
        <button
          class="btn !py-0"
          data-testid="preview-sql"
          disabled={isBusy}
          onClick={() => { resultTab.editError.value = ""; setPreviewOpen(true); }}
        >
          Preview SQL
        </button>
        <span class="text-fg-muted">·</span>
        <button
          class="btn !py-0 font-medium text-green-400"
          data-testid="commit"
          disabled={isBusy || isStatementRunning}
          title={isStatementRunning ? "A statement is running on this tab" : "Apply the pending changes"}
          onClick={handleCommit}
        >
          Commit
        </button>
        <span class="text-fg-muted">·</span>
        <button
          class="btn !py-0"
          data-testid="revert-all"
          disabled={isBusy}
          onClick={() => { resultTab.pending.value = emptyPendingEdits(); resultTab.editError.value = ""; }}
        >
          Revert all
        </button>
        {isBusy && <span class="text-fg-muted">Applying…</span>}
      </div>
      {editError && (
        <div class="whitespace-pre-wrap border-t border-line bg-red-950/40 px-3 py-1 font-mono text-[12px] text-red-400" data-testid="edit-error">
          {editError}
        </div>
      )}
      {previewOpen && (
        <PreviewModal editorTab={editorTab} resultTab={resultTab} requireTableName={isProd} onClose={() => setPreviewOpen(false)} />
      )}
    </div>
  );
}
