import { useEffect, useState } from "preact/hooks";
import { activeDialog, settleDialog } from "../state/dialogs";
import { Modal } from "./Modal";

/**
 * Renders the in-app confirm/alert dialog requested through state/dialogs.
 * The confirm button takes focus when the dialog opens, so Enter activates it natively;
 * Esc cancels from anywhere (window listener, since focus may not have moved yet).
 */
export function AppDialog() {
  const dialogRequest = activeDialog.value;
  const [typedValue, setTypedValue] = useState("");
  useEffect(() => setTypedValue(""), [dialogRequest]);
  useEffect(() => {
    if (!dialogRequest) return undefined;
    const handleKeyDown = (keyboardEvent: KeyboardEvent) => {
      if (keyboardEvent.key !== "Escape") return;
      keyboardEvent.stopPropagation();
      settleDialog(dialogRequest, false);
    };
    window.addEventListener("keydown", handleKeyDown, true);
    return () => window.removeEventListener("keydown", handleKeyDown, true);
  }, [dialogRequest]);
  if (!dialogRequest) return null;
  return (
    <Modal title={dialogRequest.title} onClose={() => settleDialog(dialogRequest, false)}>
      <p class="whitespace-pre-wrap break-words text-fg">{dialogRequest.message}</p>
      {dialogRequest.sqlPreview !== undefined && (
        <pre
          class="m-0 mt-3 max-h-72 overflow-auto whitespace-pre-wrap break-words rounded border border-control bg-field p-2 font-mono text-[12px] text-fg"
          data-testid="dialog-sql-preview"
        >
          {dialogRequest.sqlPreview}
        </pre>
      )}
      {dialogRequest.typedText !== undefined && (
        <label class="mt-3 flex flex-col gap-1 text-fg-muted">
          <span>Type <b class="font-mono text-fg">{dialogRequest.typedText}</b> to confirm</span>
          <input
            ref={(inputElement) => inputElement?.focus()}
            autoCapitalize="off" autoCorrect="off" spellcheck={false} autocomplete="off"
            data-testid="dialog-typed-input"
            class="rounded border border-control bg-field px-2 py-1 font-mono text-fg outline-none focus:border-accent focus:ring-1 focus:ring-accent"
            value={typedValue}
            onInput={(inputEvent) => setTypedValue(inputEvent.currentTarget.value)}
            onKeyDown={(keyboardEvent) => {
              if (keyboardEvent.key === "Enter" && typedValue.trim() === dialogRequest.typedText) settleDialog(dialogRequest, true);
            }}
          />
        </label>
      )}
      <div class="mt-3 flex justify-end gap-2">
        {dialogRequest.kind === "confirm" && (
          <button class="btn-secondary" onClick={() => settleDialog(dialogRequest, false)}>{dialogRequest.cancelLabel}</button>
        )}
        <button
          ref={(confirmButton) => { if (dialogRequest.typedText === undefined) confirmButton?.focus(); }}
          data-testid="dialog-confirm"
          disabled={dialogRequest.typedText !== undefined && typedValue.trim() !== dialogRequest.typedText}
          class={dialogRequest.destructive ? "btn-danger" : "btn-primary"}
          // a held Cmd+Enter that opened this dialog must not confirm it as well
          onKeyDown={(keyboardEvent) => { if (keyboardEvent.repeat) keyboardEvent.preventDefault(); }}
          onClick={() => settleDialog(dialogRequest, true)}
        >
          {dialogRequest.confirmLabel}
        </button>
      </div>
    </Modal>
  );
}
