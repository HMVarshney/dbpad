import { useState } from "preact/hooks";
import { X } from "lucide-preact";
import { runTableTab } from "../state/runner";
import { runtimeFor, type EditorTab } from "../state/store";
import { ResultView } from "./ResultsPanel";
import { TableBars } from "./TableBars";
import { TableToolbar } from "./TableToolbar";

/**
 * A table tab: toolbar strip, WHERE / ORDER BY bars and the grid, no editor. Inactive panes stay mounted but hidden.
 * Restored tabs start empty with a Load button (nothing runs on startup).
 */
export function TablePane({ editorTab, active }: { editorTab: EditorTab; active: boolean }) {
  const tabRuntime = runtimeFor(editorTab.id);
  const resultTab = tabRuntime.resultTabs.value[0];
  const [loadClicked, setLoadClicked] = useState(false);
  return (
    <div class="min-h-0 flex-1 flex-col" style={{ display: active ? "flex" : "none" }} data-testid="table-pane">
      {tabRuntime.transactionNotice.value && (
        <div
          class="flex shrink-0 items-center gap-2 border-b border-yellow-600 bg-yellow-500/20 px-3 py-1.5 font-medium text-yellow-300"
          data-testid="transaction-banner"
        >
          <span class="flex-1">Edits applied inside your open transaction — run COMMIT to keep them or ROLLBACK to discard.</span>
          <button class="btn !p-0.5" aria-label="Dismiss" onClick={() => { tabRuntime.transactionNotice.value = false; }}>
            <X size={14} />
          </button>
        </div>
      )}
      {resultTab ? (
        <ResultView key={resultTab.id} editorTab={editorTab} resultTab={resultTab} tableMode />
      ) : (
        <div class="flex min-h-0 flex-1 flex-col">
          <TableToolbar editorTab={editorTab} resultTab={undefined} selection={null} />
          <TableBars editorTab={editorTab} />
          <div class="flex flex-1 items-center justify-center">
            <button
              class="btn !bg-accent !px-4 !py-1.5 !text-white"
              data-testid="table-load"
              disabled={loadClicked || tabRuntime.runningQueryId.value !== null}
              onClick={() => { setLoadClicked(true); void runTableTab(editorTab); }}
            >
              Load
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
