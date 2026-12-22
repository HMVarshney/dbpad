import type { EditorView } from "@codemirror/view";

/** Live CodeMirror views keyed by editor tab id, so run/history actions can reach the active editor. */
const editorViews = new Map<string, EditorView>();

export function registerEditorView(tabId: string, editorView: EditorView): void {
  editorViews.set(tabId, editorView);
}

export function unregisterEditorView(tabId: string): void {
  editorViews.delete(tabId);
}

export function editorViewFor(tabId: string): EditorView | undefined {
  return editorViews.get(tabId);
}
