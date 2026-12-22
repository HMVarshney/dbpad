import { useEffect, useState } from "preact/hooks";
import { commitPendingEdits, previewPendingEdits } from "../state/editActions";
import { runtimeFor, type EditorTab, type ResultTab } from "../state/store";
import { Modal } from "./Modal";

interface PreviewModalProps {
  editorTab: EditorTab;
  resultTab: ResultTab;
  /** Prod profiles: Commit stays disabled until the table name is typed. */
  requireTableName: boolean;
  onClose: () => void;
}

/** Shows the SQL the server would run; Commit applies the pending edits. */
export function PreviewModal({ editorTab, resultTab, requireTableName, onClose }: PreviewModalProps) {
  const [statements, setStatements] = useState<string[] | null>(null);
  const [typedTableName, setTypedTableName] = useState("");
  const tableName = resultTab.editTarget.value?.table ?? "";
  const editError = resultTab.editError.value;
  const isBusy = resultTab.editBusy.value;
  const isStatementRunning = runtimeFor(editorTab.id).runningQueryId.value !== null;

  useEffect(() => {
    resultTab.editError.value = "";
    previewPendingEdits(editorTab, resultTab).then(setStatements).catch(() => setStatements([]));
  }, []);

  const tableNameConfirmed = !requireTableName || typedTableName.trim() === tableName;
  const canCommit = statements !== null && tableNameConfirmed && !isBusy && !isStatementRunning;

  const commit = async () => {
    if (await commitPendingEdits(editorTab, resultTab)) onClose();
  };

  return (
    <Modal title={requireTableName ? "Commit changes to PRODUCTION" : "Preview SQL"} onClose={onClose} wide>
      <div data-testid="preview-modal">
        <pre
          class="m-0 max-h-72 overflow-auto rounded border border-line bg-bg-0 p-2 font-mono text-[12px] text-fg"
          data-testid="preview-statements"
        >
          {statements === null ? "Loading…" : statements.length === 0 ? "(no statements)" : statements.join(";\n") + ";"}
        </pre>
        {requireTableName && (
          <label class="mt-3 flex flex-col gap-1 text-fg-muted">
            <span>Type <b class="font-mono text-fg">{tableName}</b> to enable Commit</span>
            <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
              class="rounded border border-line bg-bg-0 px-2 py-1 font-mono text-fg outline-none focus:border-accent"
              data-testid="confirm-table-name"
              autocomplete="off"
              value={typedTableName}
              onInput={(inputEvent) => setTypedTableName(inputEvent.currentTarget.value)}
            />
          </label>
        )}
        {editError && <div class="mt-2 whitespace-pre-wrap text-red-400" data-testid="modal-edit-error">{editError}</div>}
        <div class="mt-3 flex justify-end gap-2">
          <button class="btn border border-line" data-testid="preview-cancel" onClick={onClose}>Cancel</button>
          <button
            class="btn !bg-accent/80 hover:!bg-accent disabled:!bg-bg-3"
            data-testid="preview-commit"
            disabled={!canCommit}
            onClick={() => void commit()}
          >
            Commit
          </button>
        </div>
      </div>
    </Modal>
  );
}
