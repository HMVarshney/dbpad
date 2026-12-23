/** The SQL editor's look. It only uses the CSS variables of theme.css, so it follows a theme change by itself. */
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { EditorView } from "@codemirror/view";
import { tags } from "@lezer/highlight";

const color = (variableName: string, opacity = 1) => `rgb(var(--${variableName}) / ${opacity})`;

const editorLook = EditorView.theme({
  "&": { backgroundColor: color("bg-1"), color: color("syntax-text") },
  ".cm-content": { caretColor: color("link"), padding: "10px 0" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: color("link"), borderLeftWidth: "2px" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection": {
    backgroundColor: color("selection"),
  },
  ".cm-gutters": { backgroundColor: color("bg-1"), color: color("editor-gutter"), borderRight: "none", paddingLeft: "6px" },
  ".cm-activeLine": { backgroundColor: color("accent", 0.07) },
  ".cm-activeLineGutter": { backgroundColor: "transparent", color: color("fg-muted") },
  ".cm-selectionMatch": { backgroundColor: color("editor-match", 0.7) },
  "&.cm-focused .cm-matchingBracket": { backgroundColor: color("editor-match"), outline: `1px solid ${color("control")}` },
  "&.cm-focused .cm-nonmatchingBracket": { backgroundColor: color("danger", 0.25) },
  ".cm-searchMatch": { backgroundColor: color("warning", 0.3) },
  ".cm-searchMatch.cm-searchMatch-selected": { backgroundColor: color("warning", 0.55) },
  ".cm-panels": { backgroundColor: color("panel"), color: color("fg") },
  ".cm-panels.cm-panels-bottom": { borderTop: `1px solid ${color("line")}` },
  ".cm-panels.cm-panels-top": { borderBottom: `1px solid ${color("line")}` },
  ".cm-textfield": { backgroundColor: color("field"), border: `1px solid ${color("control")}`, borderRadius: "4px" },
  ".cm-button": {
    backgroundImage: "none", backgroundColor: "transparent", color: color("fg"), border: `1px solid ${color("control")}`, borderRadius: "4px",
  },
  ".cm-tooltip": {
    backgroundColor: color("bg-2"), color: color("fg"), border: `1px solid ${color("line")}`, borderRadius: "8px", boxShadow: "var(--shadow-popup)",
  },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li": { padding: "2px 8px" },
  ".cm-tooltip-autocomplete > ul > li[aria-selected]": { backgroundColor: color("selection"), color: color("fg") },
  // Set in the theme: CodeMirror's base theme would otherwise win over index.css.
  ".cm-scroller": {
    fontFamily: '"JetBrains Mono Variable", ui-monospace, SFMono-Regular, Menlo, monospace',
    fontSize: "13px",
    lineHeight: "1.7",
    fontVariantLigatures: "none",
  },
});

const syntaxColors = HighlightStyle.define([
  { tag: [tags.keyword, tags.operatorKeyword, tags.modifier, tags.typeName, tags.bool, tags.null], color: color("syntax-keyword") },
  { tag: [tags.string, tags.special(tags.string), tags.character], color: color("syntax-string") },
  { tag: [tags.number, tags.integer, tags.float], color: color("syntax-number") },
  { tag: [tags.comment, tags.lineComment, tags.blockComment], color: color("syntax-comment"), fontStyle: "italic" },
  { tag: [tags.function(tags.name), tags.standard(tags.name)], color: color("syntax-function") },
]);

export const editorTheme = [editorLook, syntaxHighlighting(syntaxColors)];
