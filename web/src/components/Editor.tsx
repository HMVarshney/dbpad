import { useEffect, useRef } from "preact/hooks";
import { Compartment, EditorState, Prec } from "@codemirror/state";
import { EditorView, keymap, lineNumbers, highlightActiveLine, drawSelection } from "@codemirror/view";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { bracketMatching, indentOnInput } from "@codemirror/language";
import { PostgreSQL, StandardSQL, sql } from "@codemirror/lang-sql";
import { autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap } from "@codemirror/autocomplete";
import { highlightSelectionMatches, searchKeymap } from "@codemirror/search";
import { oneDark } from "@codemirror/theme-one-dark";
import type { Kind } from "../types";
import { registerEditorView, unregisterEditorView } from "../state/editorRegistry";
import { updateTabSql, type EditorTab } from "../state/store";
import { cancelRunning, runAll, runAtCursor } from "../state/runner";
import { runRedisAll, runRedisAtCursor } from "../state/redisConsole";
import { consoleTextChanged } from "../state/consoles";
import { runHighlightField } from "./editorHighlight";

const PERSIST_DEBOUNCE_MS = 300;
const dialectCompartment = new Compartment();

/** Redis consoles are plain text: no SQL language, no completion of SQL words. */
function dialectFor(profileKind: Kind) {
  if (profileKind === "redis") return [];
  return sql({ dialect: profileKind === "postgres" ? PostgreSQL : StandardSQL, upperCaseKeywords: true });
}

interface EditorProps {
  editorTab: EditorTab;
  profileKind: Kind;
  active: boolean;
}

/** One CodeMirror instance per tab, kept mounted (hidden) so cursor and undo history survive tab switches. */
export function Editor({ editorTab, profileKind, active }: EditorProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const viewRef = useRef<EditorView | null>(null);

  useEffect(() => {
    let persistTimer: ReturnType<typeof setTimeout> | undefined;
    const editorView = new EditorView({
      parent: containerRef.current!,
      state: EditorState.create({
        doc: editorTab.sql,
        extensions: [
          lineNumbers(),
          history(),
          drawSelection(),
          indentOnInput(),
          bracketMatching(),
          closeBrackets(),
          autocompletion(),
          highlightActiveLine(),
          highlightSelectionMatches(),
          oneDark,
          EditorView.theme({
            "&": { backgroundColor: "#1c1e22" },
            ".cm-gutters": { backgroundColor: "#1c1e22", borderRight: "1px solid #33373d" },
            ".cm-activeLine": { backgroundColor: "#ffffff08" },
            // Set in the theme: CodeMirror's base theme would otherwise win over index.css.
            ".cm-scroller": {
              fontFamily: '"JetBrains Mono Variable", ui-monospace, SFMono-Regular, Menlo, monospace',
              fontSize: "13px",
              lineHeight: "1.6",
              fontVariantLigatures: "none",
            },
          }),
          dialectCompartment.of(dialectFor(profileKind)),
          runHighlightField,
          Prec.highest(
            keymap.of([
              {
                key: "Mod-Enter", preventDefault: true,
                run: () => { void (profileKind === "redis" ? runRedisAtCursor(editorTab) : runAtCursor(editorTab)); return true; },
              },
              {
                key: "Mod-Shift-Enter", preventDefault: true,
                run: () => { void (profileKind === "redis" ? runRedisAll(editorTab) : runAll(editorTab)); return true; },
              },
              { key: "Mod-.", preventDefault: true, run: () => { void cancelRunning(editorTab); return true; } },
            ]),
          ),
          keymap.of([
            ...closeBracketsKeymap, ...defaultKeymap, ...searchKeymap, ...historyKeymap, ...completionKeymap,
            indentWithTab,
          ]),
          EditorView.updateListener.of((viewUpdate) => {
            if (!viewUpdate.docChanged) return;
            if (editorTab.consoleId) {
              consoleTextChanged(editorTab); // autosave to the console file (debounced there)
              return;
            }
            clearTimeout(persistTimer);
            persistTimer = setTimeout(() => updateTabSql(editorTab.id, viewUpdate.state.doc.toString()), PERSIST_DEBOUNCE_MS);
          }),
        ],
      }),
    });
    viewRef.current = editorView;
    registerEditorView(editorTab.id, editorView);
    return () => {
      clearTimeout(persistTimer);
      updateTabSql(editorTab.id, editorView.state.doc.toString());
      unregisterEditorView(editorTab.id);
      editorView.destroy();
    };
  }, [editorTab.id]);

  useEffect(() => {
    viewRef.current?.dispatch({ effects: dialectCompartment.reconfigure(dialectFor(profileKind)) });
  }, [profileKind]);

  useEffect(() => {
    if (active) viewRef.current?.focus();
  }, [active]);

  return <div ref={containerRef} class="h-full w-full overflow-hidden" style={{ display: active ? "block" : "none" }} />;
}
