import { describe, expect, it } from "vitest";
import { EditorSelection, EditorState, type TransactionSpec } from "@codemirror/state";
import type { EditorView } from "@codemirror/view";
import { formatEditorView, type FormatScope, type StatementResolver } from "./formatEditor";
import { DEFAULT_FORMAT_SETTINGS, type LayoutFunction } from "./formatSql";

/** The few EditorView members formatEditorView uses, backed by a real EditorState; counts dispatches. */
class FakeEditorView {
  state: EditorState;
  dispatchCount = 0;
  constructor(documentText: string, selection: EditorSelection) {
    this.state = EditorState.create({ doc: documentText, selection });
  }
  dispatch(transactionSpec: TransactionSpec): void {
    this.dispatchCount += 1;
    this.state = this.state.update(transactionSpec).state;
  }
  asEditorView(): EditorView {
    return this as unknown as EditorView;
  }
}

/** Splits on `;` like the server (statement under the offset, trimmed start). */
const resolveStatement: StatementResolver = async (documentText, offset) => {
  let start = 0;
  const ranges: Array<{ start: number; end: number }> = [];
  for (let position = 0; position <= documentText.length; position += 1) {
    if (position === documentText.length || documentText[position] === ";") {
      const leading = documentText.slice(start, position).search(/\S/);
      if (leading >= 0) ranges.push({ start: start + leading, end: position });
      start = position + 1;
    }
  }
  return ranges.find((range) => offset >= range.start && offset <= range.end) ?? ranges.at(-1);
};

async function run(
  documentText: string, selection: EditorSelection, scope: FormatScope, layout?: LayoutFunction,
  dialect: "postgresql" | "clickhouse" = "postgresql",
) {
  const fakeView = new FakeEditorView(documentText, selection);
  const outcome = await formatEditorView({
    editorView: fakeView.asEditorView(), dialect, settings: DEFAULT_FORMAT_SETTINGS, scope, resolveStatement, layout,
  });
  return { fakeView, outcome, resultText: fakeView.state.doc.toString() };
}

const TWO_STATEMENTS = "select a from t;\nselect b,c from u where x=1;";

describe("formatEditorView regions", () => {
  it("formats only the statement under the cursor, in one transaction", async () => {
    const cursorInSecond = TWO_STATEMENTS.indexOf("where");
    const { fakeView, resultText, outcome } = await run(TWO_STATEMENTS, EditorSelection.single(cursorInSecond), "selectionOrStatement");
    expect(outcome.ok).toBe(true);
    expect(resultText.startsWith("select a from t;\n")).toBe(true);
    expect(resultText).toContain("SELECT b, c\nFROM u\nWHERE x = 1");
    expect(fakeView.dispatchCount).toBe(1);
  });

  it("formats only the selection when there is one", async () => {
    const selectionStart = TWO_STATEMENTS.indexOf("select b");
    const selectionEnd = selectionStart + "select b,c".length;
    const { resultText } = await run(TWO_STATEMENTS, EditorSelection.single(selectionStart, selectionEnd), "selectionOrStatement");
    expect(resultText.startsWith("select a from t;\n")).toBe(true);
    expect(resultText).toContain("SELECT b, c from u where x=1;");
  });

  it("formats the whole editor for scope all", async () => {
    const { resultText } = await run(TWO_STATEMENTS, EditorSelection.single(0), "all");
    expect(resultText).toBe("SELECT a\nFROM t;\nSELECT b, c\nFROM u\nWHERE x = 1;");
  });

  it("handles multi-statement text with the cursor in the first statement", async () => {
    const { resultText } = await run(TWO_STATEMENTS, EditorSelection.single(3), "selectionOrStatement");
    expect(resultText.startsWith("SELECT a\nFROM t;")).toBe(true);
    expect(resultText.endsWith("select b,c from u where x=1;")).toBe(true);
  });

  it("keeps the cursor at the same token", async () => {
    const cursor = TWO_STATEMENTS.indexOf("x=1");
    const { fakeView } = await run(TWO_STATEMENTS, EditorSelection.single(cursor), "selectionOrStatement");
    const head = fakeView.state.selection.main.head;
    expect(fakeView.state.doc.toString().slice(head).trimStart().startsWith("x")).toBe(true);
  });

  it("reports an empty editor and changes nothing", async () => {
    for (const scope of ["selectionOrStatement", "all"] as const) {
      const { fakeView, outcome } = await run("", EditorSelection.single(0), scope);
      expect(outcome).toEqual({ ok: false, reason: "Nothing to format" });
      expect(fakeView.dispatchCount).toBe(0);
    }
  });

  it("formats ClickHouse text and keeps its parameters", async () => {
    const { resultText } = await run("select * from t where id={id:UInt64}", EditorSelection.single(0), "all", undefined, "clickhouse");
    expect(resultText).toContain("{id:UInt64}");
  });
});

describe("formatEditorView refusal", () => {
  it("leaves the text untouched and says why when the formatter breaks the query", async () => {
    const breakingLayout: LayoutFunction = (sqlText) => sqlText.replace("select", "select distinct");
    const { fakeView, outcome, resultText } = await run(TWO_STATEMENTS, EditorSelection.single(0), "all", breakingLayout);
    expect(outcome.ok).toBe(false);
    if (!outcome.ok) expect(outcome.reason).toContain("would change the query");
    expect(resultText).toBe(TWO_STATEMENTS);
    expect(fakeView.dispatchCount).toBe(0);
  });

  it("refuses when the statement lookup fails", async () => {
    const fakeView = new FakeEditorView(TWO_STATEMENTS, EditorSelection.single(0));
    const outcome = await formatEditorView({
      editorView: fakeView.asEditorView(), dialect: "postgresql", settings: DEFAULT_FORMAT_SETTINGS, scope: "selectionOrStatement",
      resolveStatement: () => Promise.reject(new Error("offline")),
    });
    expect(outcome).toEqual({ ok: false, reason: "Not formatted: offline" });
    expect(fakeView.state.doc.toString()).toBe(TWO_STATEMENTS);
  });
});
