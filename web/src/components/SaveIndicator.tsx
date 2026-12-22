import { consoleSaveStatuses, resolveConflict, retryConsoleSave } from "../state/consoles";
import type { EditorTab } from "../state/store";

/** The tiny save state of a saved console in its toolbar: saved / saving… / not saved — retry. */
export function SaveIndicator({ editorTab }: { editorTab: EditorTab }) {
  const status = consoleSaveStatuses.value[editorTab.id];
  if (!editorTab.consoleId || status === undefined) return null;
  if (status === "failed") {
    return (
      <button
        class="ml-2 text-[11px] text-warning hover:underline" data-testid="save-state" data-save-state="failed"
        title="The console could not be saved; your text is kept locally. Click to retry now."
        onClick={() => void retryConsoleSave(editorTab)}
      >not saved — retry</button>
    );
  }
  if (status === "conflict") {
    return (
      <button
        class="ml-2 text-[11px] text-warning hover:underline" data-testid="save-state" data-save-state="conflict"
        title="The file changed on disk. Click to choose." onClick={() => void resolveConflict(editorTab)}
      >changed on disk — resolve</button>
    );
  }
  return (
    <span class="toolbar-optional ml-2 text-[11px] text-fg-muted" data-testid="save-state" data-save-state={status} title={`${editorTab.title}.sql`}>
      {status === "saving" ? "saving…" : "saved"}
    </span>
  );
}
