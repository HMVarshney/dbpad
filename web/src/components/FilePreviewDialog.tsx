import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { Check, Copy } from "lucide-preact";
import { EditorState } from "@codemirror/state";
import { EditorView, drawSelection, keymap, lineNumbers } from "@codemirror/view";
import { defaultKeymap } from "@codemirror/commands";
import { copyText } from "../state/explorer";
import { closeFilePreview, type FilePreview } from "../state/filePreview";
import type { FileContent } from "../types";
import { editorTheme } from "./editorTheme";
import { formatBytes } from "./explorer/format";
import { Modal } from "./Modal";

/** Read-only view of a file's text, as plain text (never as HTML). */
function TextViewer({ text }: { text: string }) {
  const containerRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const editorView = new EditorView({
      parent: containerRef.current!,
      state: EditorState.create({
        doc: text,
        extensions: [
          lineNumbers(), drawSelection(), EditorView.lineWrapping, EditorState.readOnly.of(true),
          editorTheme, keymap.of(defaultKeymap),
        ],
      }),
    });
    editorView.focus(); // Cmd+A and Cmd+C work at once
    return () => editorView.destroy();
  }, [text]);
  return <div ref={containerRef} data-testid="file-preview-text" class="max-h-[60vh] overflow-auto rounded border border-control" />;
}

function FileBody({ content }: { content: FileContent }) {
  if (content.kind === "image") {
    return (
      <img
        data-testid="file-preview-image" class="mx-auto block max-h-[60vh] max-w-full object-contain"
        src={`data:${content.mime};base64,${content.base64}`} alt={content.path}
      />
    );
  }
  if (!content.text) return <p class="m-0 text-fg-muted" data-testid="file-preview-empty">This file is empty.</p>;
  return (
    <>
      {content.truncated && (
        <p class="m-0 mb-2 text-[12px] text-fg-muted" data-testid="file-preview-truncated">
          {`Showing the first 1 MB of text; the file is ${formatBytes(content.size)}`}
        </p>
      )}
      <TextViewer text={content.text} />
    </>
  );
}

export function FilePreviewDialog({ preview }: { preview: FilePreview }) {
  const bodyRef = useRef<HTMLDivElement>(null);
  const [copied, setCopied] = useState(false);
  // Modal hears Esc only while the focus is inside it; the loading, error and image states have nothing else to focus
  useLayoutEffect(() => { bodyRef.current?.focus(); }, []);
  const text = preview.status === "loaded" && preview.content.kind === "text" ? preview.content.text : undefined;
  const copy = async () => {
    await copyText(text ?? "");
    setCopied(true);
    setTimeout(() => setCopied(false), 1200);
  };
  return (
    <Modal title={preview.path.slice(preview.path.lastIndexOf("/") + 1)} onClose={closeFilePreview} wide>
      <div ref={bodyRef} tabIndex={-1} class="outline-none" data-testid="file-preview">
        {preview.status === "loading" && <p class="m-0 text-fg-muted" data-testid="file-preview-loading">Loading…</p>}
        {preview.status === "error" && <p class="m-0 break-words text-danger" data-testid="file-preview-error">{preview.message}</p>}
        {preview.status === "loaded" && <FileBody content={preview.content} />}
        <div class="mt-3 flex justify-end gap-2">
          {text && (
            <button class="btn-secondary" data-testid="file-preview-copy" onClick={() => void copy()}>
              {copied ? <Check size={13} /> : <Copy size={13} />} {copied ? "Copied" : "Copy"}
            </button>
          )}
          <button class="btn-primary" onClick={closeFilePreview}>Close</button>
        </div>
      </div>
    </Modal>
  );
}
