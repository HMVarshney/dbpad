import { ApiError, applyEdit, previewEdit } from "../api";
import type { EditRequest } from "../types";
import { buildRowChanges, emptyPendingEdits } from "./edits";
import { rerunResult } from "./runner";
import { runtimeFor, type EditorTab, type ResultTab } from "./store";

export const BUSY_MESSAGE = "A statement is running on this tab. Wait for it to finish, then try again.";
export const TABLE_CHANGED_MESSAGE =
  "The table changed since this query ran. Re-run the query to see the current data (your pending edits are kept until you do).";
export const READ_ONLY_MESSAGE = "This profile is read-only: edits are not allowed.";

/** Turns an API failure into the text shown in the pending-changes bar. */
export function editErrorMessage(requestError: unknown): string {
  if (requestError instanceof ApiError) {
    if (requestError.status === 409) {
      return /running|busy/i.test(requestError.message) ? BUSY_MESSAGE : TABLE_CHANGED_MESSAGE;
    }
    if (requestError.status === 403) return READ_ONLY_MESSAGE;
    return requestError.message;
  }
  return requestError instanceof Error ? requestError.message : String(requestError);
}

/** Builds the request for preview/apply; throws if the result has no edit target. */
function buildEditRequest(editorTab: EditorTab, resultTab: ResultTab): EditRequest {
  const editTarget = resultTab.editTarget.peek();
  if (!editTarget || !editTarget.editable) throw new Error("This result is read-only.");
  return {
    sessionId: editorTab.id,
    profileId: editorTab.profileId,
    database: editorTab.database || undefined,
    columns: resultTab.columns.peek(),
    target: editTarget,
    changes: buildRowChanges(editTarget, resultTab.rows, resultTab.pending.peek()),
  };
}

/** Statements the server would run (display only). Failures land in `resultTab.editError` and rethrow. */
export async function previewPendingEdits(editorTab: EditorTab, resultTab: ResultTab): Promise<string[]> {
  try {
    return await previewEdit(buildEditRequest(editorTab, resultTab));
  } catch (requestError) {
    resultTab.editError.value = editErrorMessage(requestError);
    throw requestError;
  }
}

/**
 * Applies the pending edits. On success clears them and re-runs the statement; on any error the pending edits
 * stay and the message goes to `resultTab.editError`. Resolves true on success.
 */
export async function commitPendingEdits(editorTab: EditorTab, resultTab: ResultTab): Promise<boolean> {
  if (resultTab.editBusy.peek() || runtimeFor(editorTab.id).runningQueryId.peek() !== null) return false;
  resultTab.editBusy.value = true;
  resultTab.editError.value = "";
  try {
    const editResult = await applyEdit(buildEditRequest(editorTab, resultTab));
    resultTab.pending.value = emptyPendingEdits();
    if (editResult.inUserTransaction) runtimeFor(editorTab.id).transactionNotice.value = true;
    await rerunResult(editorTab, resultTab);
    return true;
  } catch (requestError) {
    resultTab.editError.value = editErrorMessage(requestError);
    return false;
  } finally {
    resultTab.editBusy.value = false;
  }
}
