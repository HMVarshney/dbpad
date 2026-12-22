import { Transaction } from "@codemirror/state";
import type { EditorView } from "@codemirror/view";
import {
  formatSqlText, mapOffsetByNonWhitespace, NOTHING_TO_FORMAT, type FormatDialect, type FormatOutcome, type FormatSettings, type LayoutFunction,
} from "./formatSql";

export type FormatScope = "selectionOrStatement" | "all";

export interface StatementRange {
  start: number;
  end: number;
}

/** Finds the statement under `offset` (the server's splitter, same as Run). */
export type StatementResolver = (documentText: string, offset: number) => Promise<StatementRange | undefined>;

export interface FormatRequest {
  editorView: EditorView;
  dialect: FormatDialect;
  settings: FormatSettings;
  scope: FormatScope;
  resolveStatement: StatementResolver;
  /** Defaults to dbpad's own layout; tests inject a broken one to exercise the refusal path. */
  layout?: LayoutFunction;
}

/**
 * Formats the selection, the statement at the cursor, or the whole document and applies it as ONE transaction
 * (one undo step). Leaves the document untouched and returns the reason when formatting is refused.
 */
export async function formatEditorView(request: FormatRequest): Promise<FormatOutcome> {
  const { editorView, dialect, settings, scope, resolveStatement, layout } = request;
  const snapshotDoc = editorView.state.doc;
  const documentText = snapshotDoc.toString();
  const selectionRange = editorView.state.selection.main;

  let from = 0;
  let to = documentText.length;
  let regionIsSelection = false;
  if (scope === "selectionOrStatement") {
    if (!selectionRange.empty && documentText.slice(selectionRange.from, selectionRange.to).trim()) {
      from = selectionRange.from;
      to = selectionRange.to;
      regionIsSelection = true;
    } else {
      if (!documentText.trim()) return { ok: false, reason: NOTHING_TO_FORMAT };
      let statementRange: StatementRange | undefined;
      try {
        statementRange = await resolveStatement(documentText, selectionRange.head);
      } catch (resolveError) {
        return { ok: false, reason: `Not formatted: ${resolveError instanceof Error ? resolveError.message : String(resolveError)}` };
      }
      if (!statementRange) return { ok: false, reason: "No statement at the cursor" };
      from = statementRange.start;
      to = statementRange.end;
    }
  }

  const regionText = documentText.slice(from, to);
  const outcome = formatSqlText(regionText, dialect, settings, layout);
  if (!outcome.ok) return outcome;
  if (editorView.state.doc !== snapshotDoc) return { ok: false, reason: "Not formatted: the editor changed meanwhile" };
  if (outcome.text === regionText) return outcome;

  const mapPosition = (originalPosition: number): number =>
    from + mapOffsetByNonWhitespace(regionText, outcome.text, Math.min(Math.max(originalPosition - from, 0), regionText.length));
  const newSelection = regionIsSelection
    ? { anchor: from, head: from + outcome.text.length }
    : { anchor: mapPosition(selectionRange.anchor), head: mapPosition(selectionRange.head) };
  editorView.dispatch({
    changes: { from, to, insert: outcome.text },
    selection: newSelection,
    scrollIntoView: true,
    annotations: Transaction.userEvent.of("input.format"),
  });
  return outcome;
}
