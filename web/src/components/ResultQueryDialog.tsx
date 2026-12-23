import { useEffect, useRef, useState } from "preact/hooks";
import { Check, Copy, FileCode } from "lucide-preact";
import { EditorState } from "@codemirror/state";
import { EditorView, drawSelection, keymap, lineNumbers } from "@codemirror/view";
import { defaultKeymap } from "@codemirror/commands";
import type { Kind } from "../types";
import { dialectOf } from "../state/runner";
import type { EditorTab, ResultTab } from "../state/store";
import { sqlLanguageFor } from "./Editor";
import { editorTheme } from "./editorTheme";
import { Modal } from "./Modal";

/** Read-only view of the statement a result came from, exactly as it was sent to the server. */
export function ResultQueryDialog({ resultTab, title, profileKind, onClose }: {
  resultTab: ResultTab; title: string; profileKind: Kind; onClose: () => void;
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    const editorView = new EditorView({
      parent: containerRef.current!,
      state: EditorState.create({
        doc: resultTab.sql,
        extensions: [
          lineNumbers(), drawSelection(), EditorView.lineWrapping, EditorState.readOnly.of(true),
          editorTheme, sqlLanguageFor(profileKind), keymap.of(defaultKeymap),
        ],
      }),
    });
    editorView.focus(); // Esc, Cmd+A and Cmd+C work at once
    return () => editorView.destroy();
  }, []);
  const copy = async () => {
    await navigator.clipboard.writeText(resultTab.sql);
    setCopied(true);
    setTimeout(() => setCopied(false), 1200);
  };
  return (
    <Modal title={title} onClose={onClose} wide>
      <div data-testid="result-query">
        {resultTab.sql !== resultTab.originalSql && (
          <p class="m-0 mb-2 text-[12px] text-fg-muted" data-testid="result-query-wrapped">
            Your statement, with the sort and filter chosen in the grid added around it.
          </p>
        )}
        <div ref={containerRef} class="max-h-[60vh] overflow-auto rounded border border-control" />
        <div class="mt-3 flex justify-end gap-2">
          <button class="btn-secondary" data-testid="result-query-copy" onClick={() => void copy()}>
            {copied ? <Check size={13} /> : <Copy size={13} />} {copied ? "Copied" : "Copy"}
          </button>
          <button class="btn-primary" onClick={onClose}>Close</button>
        </div>
      </div>
    </Modal>
  );
}

/** The "View query" icon in the toolbar above a grid (consoles and table tabs). */
export function ViewQueryButton({ editorTab, resultTab }: { editorTab: EditorTab; resultTab: ResultTab }) {
  const [isQueryShown, setQueryShown] = useState(false);
  return (
    <>
      <button
        class="grid-tool" data-testid="result-view-query" aria-label="View query" title="View the executed query"
        onClick={() => setQueryShown(true)}
      >
        <FileCode size={14} />
      </button>
      {isQueryShown && (
        <ResultQueryDialog
          resultTab={resultTab} title={resultTab.customTitle.value || "Executed query"}
          profileKind={dialectOf(editorTab)} onClose={() => setQueryShown(false)}
        />
      )}
    </>
  );
}
