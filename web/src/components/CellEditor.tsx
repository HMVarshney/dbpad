import { useRef } from "preact/hooks";

interface CellEditorProps {
  initialText: string;
  /** Committing text equal to this is a no-op (keeps NULL cells NULL when nothing was typed). */
  baselineText: string;
  alignRight: boolean;
  /** `moveRight` is true when the commit came from Tab. */
  onCommit: (editedText: string, moveRight: boolean) => void;
  onCancel: () => void;
}

/** Inline text input laid over a grid cell. Enter/Tab/blur commit, Esc cancels. */
export function CellEditor({ initialText, baselineText, alignRight, onCommit, onCancel }: CellEditorProps) {
  const inputRef = useRef<HTMLInputElement>(null);
  const finishedRef = useRef(false);

  // Focus as soon as the element exists: keys typed right after the first character must land in the input.
  const focusOnMount = (inputElement: HTMLInputElement | null) => {
    inputRef.current = inputElement;
    if (!inputElement || inputElement === document.activeElement) return;
    inputElement.focus();
    const caretPosition = inputElement.value.length;
    inputElement.setSelectionRange(caretPosition, caretPosition);
  };

  const finish = (editedText: string | null, moveRight = false) => {
    if (finishedRef.current) return;
    finishedRef.current = true;
    if (editedText === null || editedText === baselineText) onCancel();
    else onCommit(editedText, moveRight);
  };

  return (
    <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
      ref={focusOnMount}
      class={`absolute inset-0 z-10 w-full border-0 bg-grid-bg px-2 font-mono text-[13px] text-fg outline outline-1 -outline-offset-1 outline-grid-selectionBorder ${
        alignRight ? "text-right" : ""
      }`}
      data-testid="cell-editor"
      autocomplete="off"
      defaultValue={initialText}
      onKeyDown={(keyboardEvent) => {
        keyboardEvent.stopPropagation(); // the grid's arrow/copy shortcuts must not fire while typing
        if (keyboardEvent.key === "Enter") {
          keyboardEvent.preventDefault();
          finish(keyboardEvent.currentTarget.value);
        } else if (keyboardEvent.key === "Tab") {
          keyboardEvent.preventDefault();
          finish(keyboardEvent.currentTarget.value, true);
        } else if (keyboardEvent.key === "Escape") {
          keyboardEvent.preventDefault();
          finish(null);
        }
      }}
      onBlur={(blurEvent) => finish(blurEvent.currentTarget.value)}
      onMouseDown={(mouseEvent) => mouseEvent.stopPropagation()}
      onDblClick={(doubleClickEvent) => doubleClickEvent.stopPropagation()}
    />
  );
}
