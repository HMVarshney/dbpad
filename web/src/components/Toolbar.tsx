import { modifierLabel, shiftLabel } from "../platform";
import { useEffect } from "preact/hooks";
import { ChevronDown, Database, History, ListTree, Lock, Play, PlayCircle, Square } from "lucide-preact";
import { showButtonMenu } from "./explorer/ContextMenu";
import { databaseSelections, knownDatabaseInfos, loadDatabases } from "../state/explorer";
import { FormatControl } from "./format/FormatControl";
import { EngineTile } from "./EngineTile";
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
  const isSupported = profile !== undefined && profile.kind !== "redis" && profile.kind !== "s3";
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
    <label class="ml-1 flex min-w-0 items-center gap-1 whitespace-nowrap text-fg-muted">
      <Database size={13} class="toolbar-wide shrink-0" aria-label="Database" />
      <select
        data-testid="database-selector" title="Database"
        class="min-w-0 max-w-[200px] rounded border border-control bg-field px-1.5 py-1 text-fg"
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

function ConnectionChip({ editorTab }: { editorTab: EditorTab }) {
  const profile = findProfile(editorTab.profileId);
  if (!profile) return null;
  return (
    <span class="flex shrink-0 items-center gap-1.5" data-testid="toolbar-connection" title={`${profile.name} (${profile.host})`}>
      <span class="toolbar-wide"><EngineTile profile={profile} /></span>
      <span class="toolbar-optional max-w-[160px] truncate font-medium">{profile.name}</span>
      {profile.prod && <span class="rounded bg-dangerSolid px-1.5 py-px text-[10px] font-semibold uppercase text-white">prod</span>}
      {profile.readOnly && <Lock size={11} class="shrink-0 text-fg-muted" aria-label="read-only" />}
    </span>
  );
}

export function Toolbar({ editorTab, active }: { editorTab: EditorTab; active: boolean }) {
  const isRunning = runtimeFor(editorTab.id).runningQueryId.value !== null;
  const canAnalyze = findProfile(editorTab.profileId)?.kind === "postgres";
  const canExplain = findProfile(editorTab.profileId)?.kind !== "s3";
  const { execution, parallelLimit, onFailure } = runSettings.value;
  const runModeLabel = [execution === "parallel" ? `×${parallelLimit}` : "", onFailure === "skip" ? "skip errors" : ""]
    .filter(Boolean).join(" · ");
  return (
    <div class="app-toolbar relative z-20 flex h-11 shrink-0 items-center gap-0.5 border-b border-line px-2">
      <button class="btn-primary mr-1" disabled={isRunning} onClick={() => void runAtCursor(editorTab)} title={`Run statement (${modifierLabel}Enter)`}>
        <Play size={12} fill="currentColor" /> <span class="toolbar-label">Run</span>
      </button>
      <button class="btn" disabled={isRunning} onClick={() => void runAll(editorTab)} title={`Run all (${modifierLabel}${shiftLabel}Enter)`}>
        <PlayCircle size={14} class="text-link" /> <span class="toolbar-label">Run all</span>
        {runModeLabel && <span class="toolbar-optional text-[11px] text-fg-muted" data-testid="run-mode">{runModeLabel}</span>}
      </button>
      <RunSettingsControl editorTab={editorTab} />
      {canExplain && <button
        class={`btn toolbar-wide ${canAnalyze ? "!rounded-r-none !pr-1" : ""}`} disabled={isRunning} onClick={() => void explainAtCursor(editorTab, "plan")} data-testid="explain"
        title="Show the execution plan of the selection or current statement (does not run it)"
      >
        <ListTree size={14} /> <span class="toolbar-label">Explain</span>
      </button>}
      {canAnalyze && (
        <button
          class="btn toolbar-wide !rounded-l-none !px-1" disabled={isRunning} data-testid="explain-menu" title="More explain options" aria-label="More explain options"
          onClick={(mouseEvent) => showButtonMenu(mouseEvent, [{
            label: "Explain analyze", title: "EXPLAIN ANALYZE: runs the statement for real and shows actual timings (plain SELECT only)",
            onSelect: () => { void explainAtCursor(editorTab, "analyze"); },
          }])}
        >
          <ChevronDown size={12} />
        </button>
      )}
      <button class="btn" disabled={!isRunning} onClick={() => void cancelRunning(editorTab)} title="Cancel" aria-label="Cancel">
        <Square size={13} class="text-danger" />
      </button>
      <div class="toolbar-wide ml-1"><FormatControl editorTab={editorTab} /></div>
      {runtimeFor(editorTab.id).inTransaction.value && (
        <span
          class="ml-1 rounded bg-warning/20 px-1.5 py-0.5 text-[11px] font-semibold text-warning"
          title="Open transaction — COMMIT or ROLLBACK"
          data-testid="tx-badge"
        >
          TX
        </span>
      )}
      <span class="flex-1" />
      <ConnectionChip editorTab={editorTab} />
      <DatabaseSelector editorTab={editorTab} active={active} />
      <label class="toolbar-wide ml-1 flex min-w-0 items-center gap-1 whitespace-nowrap text-fg-muted">
        <span class="toolbar-optional">Row cap</span>
        <select
          title="Row cap" class="rounded border border-control bg-field px-1.5 py-1 text-fg"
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
        class={`btn ml-1 ${historyOpen.value ? "!bg-bg-3" : ""}`}
        title="Query history" aria-label="History"
        onClick={() => { historyOpen.value = !historyOpen.value; }}
      >
        <History size={14} />
      </button>
    </div>
  );
}
