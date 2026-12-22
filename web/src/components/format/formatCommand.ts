import { fetchStatements } from "../../api";
import { editorViewFor } from "../../state/editorRegistry";
import { formatSettings, setFormatNotice } from "../../state/format";
import { activeTab, findProfile, type EditorTab } from "../../state/store";
import { isFormatShortcut } from "./formatShortcut";
import { formatEditorView, type FormatScope, type StatementResolver } from "./formatEditor";
import { NOTHING_TO_FORMAT, type FormatDialect } from "./formatSql";

const resolveStatementOnServer = (editorTab: EditorTab): StatementResolver => async (documentText, offset) => {
  const profileKind = findProfile(editorTab.profileId)?.kind ?? "postgres";
  const statementsResponse = await fetchStatements(documentText, profileKind, offset);
  const currentStatement = statementsResponse.current;
  return currentStatement?.text.trim() ? { start: currentStatement.start, end: currentStatement.end } : undefined;
};

export function dialectOfTab(editorTab: EditorTab): FormatDialect | undefined {
  const profileKind = findProfile(editorTab.profileId)?.kind ?? "postgres";
  if (profileKind === "postgres") return "postgresql";
  if (profileKind === "clickhouse") return "clickhouse";
  return undefined;
}

/** Cmd+Alt+L / toolbar button: reformat the selection if there is one, otherwise the whole console. */
export async function reformatTab(editorTab: EditorTab): Promise<void> {
  const editorView = editorViewFor(editorTab.id);
  if (!editorView || editorTab.kind !== "console" || findProfile(editorTab.profileId)?.kind === "redis") return;
  const hasSelection = !editorView.state.selection.main.empty;
  const scope: FormatScope = hasSelection ? "selectionOrStatement" : "all";
  const dialect = dialectOfTab(editorTab);
  if (!dialect) {
    setFormatNotice(editorTab.id, "Formatting supports Postgres and ClickHouse only");
    return;
  }
  try {
    const outcome = await formatEditorView({
      editorView, dialect, settings: formatSettings.value, scope,
      resolveStatement: resolveStatementOnServer(editorTab),
    });
    setFormatNotice(editorTab.id, outcome.ok || outcome.reason === NOTHING_TO_FORMAT ? null : outcome.reason);
  } catch (formatError) {
    setFormatNotice(editorTab.id, `Not formatted: ${formatError instanceof Error ? formatError.message : String(formatError)}`);
  }
}

/** App-wide Cmd+Option+L: formats the active console wherever focus is (editor, grid, sidebar). */
export function installFormatShortcut(): void {
  window.addEventListener("keydown", (keyboardEvent) => {
    if (!isFormatShortcut(keyboardEvent)) return;
    const currentTab = activeTab();
    if (!currentTab || currentTab.kind !== "console" || findProfile(currentTab.profileId)?.kind === "redis") return; // Redis commands are not SQL
    keyboardEvent.preventDefault();
    keyboardEvent.stopPropagation();
    void reformatTab(currentTab);
  }, { capture: true });
}
