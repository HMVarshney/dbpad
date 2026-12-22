import { StateEffect, StateField } from "@codemirror/state";
import { Decoration, EditorView, type DecorationSet } from "@codemirror/view";

const setHighlight = StateEffect.define<{ from: number; to: number } | null>();
const HIGHLIGHT_DURATION_MS = 600;

export const runHighlightField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(decorations, transaction) {
    let updatedDecorations = decorations.map(transaction.changes);
    for (const effect of transaction.effects) {
      if (!effect.is(setHighlight)) continue;
      updatedDecorations = effect.value && effect.value.to > effect.value.from
        ? Decoration.set([Decoration.mark({ class: "cm-running-statement" }).range(effect.value.from, effect.value.to)])
        : Decoration.none;
    }
    return updatedDecorations;
  },
  provide: (field) => EditorView.decorations.from(field),
});

/** Briefly highlights the statement being run. */
export function highlightRange(editorView: EditorView, from: number, to: number): void {
  const docLength = editorView.state.doc.length;
  editorView.dispatch({ effects: setHighlight.of({ from: Math.min(from, docLength), to: Math.min(to, docLength) }) });
  setTimeout(() => editorView.dispatch({ effects: setHighlight.of(null) }), HIGHLIGHT_DURATION_MS);
}
