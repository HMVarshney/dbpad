import { useEffect } from "preact/hooks";
import { History, ListTree, Play, PlayCircle, Square } from "lucide-preact";
import { databaseSelections, knownDatabaseInfos, loadDatabases } from "../state/explorer";
import { FormatControl } from "./format/FormatControl";
import { SaveIndicator } from "./SaveIndicator";
import { toolbarDatabaseOptions } from "./explorer/databaseSelection";
import { changeTabDatabase } from "../state/tabActions";
import { runSettings } from "../state/runSettings";
import { RunSettingsControl } from "./RunSettingsControl";
import { cancelRunning, changeRowCap, explainAtCursor, runAll, runAtCursor } from "../state/runner";
import {
  editorTabs, findProfile, historyOpen, ROW_CAP_OPTIONS, rowCap, runtimeFor, type EditorTab,
} from "../state/store";

/** DataGrip-style database selector of one editor tab (options come from the cached database list). */
function DatabaseSelector({ editorTab, active }: { editorTab: EditorTab; active: boolean }) {
  const profile = findProfile(editorTab.profileId);
  const isSupported = profile !== undefined && profile.kind !== "redis";
  useEffect(() => {
    if (active && isSupported) void loadDatabases(editorTab.profileId);
  }, [active, isSupported, editorTab.profileId]);
  if (!isSupported) return null;
  void editorTabs.value;
  const currentDatabase = editorTab.database || profile.database;
  // Only the databases selected for the connection, plus this tab's own database if it was deselected since.
  const databaseOptions = toolbarDatabaseOptions(
    knownDatabaseInfos(editorTab.profileId), databaseSelections.value[editorTab.profileId], currentDatabase,
  );
  return (
    <label class="ml-2 flex items-center gap-1 text-fg-muted">
      Database
      <select
        data-testid="database-selector"
        class="max-w-[200px] rounded border border-line bg-bg-0 px-1 py-0.5 text-fg"
        value={currentDatabase}
        onChange={(changeEvent) => {
          const selectElement = changeEvent.currentTarget;
          void changeTabDatabase(editorTab, selectElement.value).then((switched) => {
            if (!switched) selectElement.value = editorTab.database || profile.database;
          });
        }}
      >
        {databaseOptions.map((option) => (
          // WebKit draws native menus and ignores option colours, so a deselected current database also says so in text
          <option
            key={option.name} value={option.name} data-muted={option.muted ? "true" : undefined}
            class={option.muted ? "text-fg-muted" : undefined}
          >
            {option.muted ? `${option.name} (not selected)` : option.name}
          </option>
        ))}
      </select>
    </label>
  );
}

export function Toolbar({ editorTab, active }: { editorTab: EditorTab; active: boolean }) {
  const isRunning = runtimeFor(editorTab.id).runningQueryId.value !== null;
  const modifierLabel = navigator.platform.includes("Mac") ? "⌘" : "Ctrl+";
  const { execution, parallelLimit, onFailure } = runSettings.value;
  const runModeLabel = [execution === "parallel" ? `×${parallelLimit}` : "", onFailure === "skip" ? "skip errors" : ""]
    .filter(Boolean).join(" · ");
  return (
    <div class="flex h-8 shrink-0 items-center gap-1 border-b border-line bg-bg-1 px-2">
      <button class="btn" disabled={isRunning} onClick={() => void runAtCursor(editorTab)} title={`Run statement (${modifierLabel}Enter)`}>
        <Play size={14} class="text-green-400" /> Run
      </button>
      <button class="btn" disabled={isRunning} onClick={() => void runAll(editorTab)} title={`Run all (${modifierLabel}⇧Enter)`}>
        <PlayCircle size={14} class="text-green-400" /> Run all
        {runModeLabel && <span class="text-[11px] text-fg-muted" data-testid="run-mode">{runModeLabel}</span>}
      </button>
      <RunSettingsControl editorTab={editorTab} />
      <button
        class="btn" disabled={isRunning} onClick={() => void explainAtCursor(editorTab, "plan")} data-testid="explain"
        title="Show the execution plan of the selection or current statement (does not run it)"
      >
        <ListTree size={14} /> Explain
      </button>
      {findProfile(editorTab.profileId)?.kind === "postgres" && (
        <button
          class="btn" disabled={isRunning} onClick={() => void explainAtCursor(editorTab, "analyze")} data-testid="explain-analyze"
          title="EXPLAIN ANALYZE: runs the statement for real and shows actual timings (plain SELECT only)"
        >
          Explain analyze
        </button>
      )}
      <button class="btn" disabled={!isRunning} onClick={() => void cancelRunning(editorTab)} title="Cancel">
        <Square size={13} class="text-red-400" /> Cancel
      </button>
      <div class="ml-1"><FormatControl editorTab={editorTab} /></div>
      {runtimeFor(editorTab.id).inTransaction.value && (
        <span
          class="ml-1 rounded bg-amber-500/25 px-1.5 py-0.5 text-[11px] font-semibold text-amber-300"
          title="Open transaction — COMMIT or ROLLBACK"
          data-testid="tx-badge"
        >
          TX
        </span>
      )}
      <DatabaseSelector editorTab={editorTab} active={active} />
      <label class="ml-2 flex items-center gap-1 text-fg-muted">
        Row cap
        <select
          class="rounded border border-line bg-bg-0 px-1 py-0.5 text-fg"
          value={rowCap.value}
          onChange={(changeEvent) => void changeRowCap(editorTab, Number(changeEvent.currentTarget.value))}
        >
          {ROW_CAP_OPTIONS.map((rowCapOption) => (
            <option key={rowCapOption} value={rowCapOption}>{rowCapOption.toLocaleString()}</option>
          ))}
        </select>
      </label>
      <SaveIndicator editorTab={editorTab} />
      <button
        class={`btn ml-auto ${historyOpen.value ? "!bg-bg-3" : ""}`}
        onClick={() => { historyOpen.value = !historyOpen.value; }}
      >
        <History size={14} /> History
      </button>
    </div>
  );
}
