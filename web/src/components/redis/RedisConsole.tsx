import { useEffect, useMemo, useState } from "preact/hooks";
import { History, Play, PlayCircle, Trash2 } from "lucide-preact";
import { ensureRedisDatabases, redisDatabaseCount } from "../../state/explorer";
import { clearRedisOutput, redisConsoleFor, runRedisAll, runRedisAtCursor, type RedisOutputEntry } from "../../state/redisConsole";
import { replyView, type ReplyScalar } from "../../state/redisReply";
import { changeRedisConsoleDatabase } from "../../state/tabActions";
import { createResultTab, editorTabs, findProfile, historyOpen, type EditorTab } from "../../state/store";
import { Grid, type GridSelection } from "../Grid";
import { HEADER_HEIGHT, ROW_HEIGHT } from "../gridMeasure";
import { SaveIndicator } from "../SaveIndicator";

const MAX_VISIBLE_GRID_ROWS = 10;

/** Run / Run all / database selector / History. No Format, no row cap: those are SQL only. */
export function RedisToolbar({ editorTab, active }: { editorTab: EditorTab; active: boolean }) {
  const running = redisConsoleFor(editorTab.id).running.value;
  const modifierLabel = navigator.platform.includes("Mac") ? "⌘" : "Ctrl+";
  const profile = findProfile(editorTab.profileId);
  useEffect(() => {
    if (active) void ensureRedisDatabases(editorTab.profileId);
  }, [active, editorTab.profileId]);
  void editorTabs.value;
  const currentDatabase = editorTab.database || profile?.database || "0";
  const databaseCount = Math.max(redisDatabaseCount(editorTab.profileId), Number(currentDatabase) + 1);
  return (
    <div class="flex h-8 shrink-0 items-center gap-1 border-b border-line bg-bg-1 px-2" data-testid="redis-toolbar">
      <button class="btn" disabled={running} data-testid="redis-run" onClick={() => void runRedisAtCursor(editorTab)} title={`Run the current line (${modifierLabel}Enter)`}>
        <Play size={14} class="text-green-400" /> Run
      </button>
      <button class="btn" disabled={running} data-testid="redis-run-all" onClick={() => void runRedisAll(editorTab)} title="Run every line that does not start with #">
        <PlayCircle size={14} class="text-green-400" /> Run all
      </button>
      <label class="ml-2 flex items-center gap-1 text-fg-muted">
        Database
        <select
          data-testid="redis-database-selector" class="max-w-[200px] rounded border border-line bg-bg-0 px-1 py-0.5 text-fg" value={currentDatabase}
          onChange={(changeEvent) => changeRedisConsoleDatabase(editorTab, changeEvent.currentTarget.value)}
        >
          {Array.from({ length: databaseCount }, (_unused, databaseIndex) => (
            <option key={databaseIndex} value={String(databaseIndex)}>{`db${databaseIndex}`}</option>
          ))}
        </select>
      </label>
      <SaveIndicator editorTab={editorTab} />
      <button class={`btn ml-auto ${historyOpen.value ? "!bg-bg-3" : ""}`} onClick={() => { historyOpen.value = !historyOpen.value; }}>
        <History size={14} /> History
      </button>
    </div>
  );
}

function ReplyGrid({ columns, rows }: { columns: string[]; rows: ReplyScalar[][] }) {
  const resultTab = useMemo(() => {
    const created = createResultTab("", 0);
    created.columns.value = columns.map((columnName) => ({ name: columnName, type: columnName === "index" ? "integer" : "string" }));
    created.rows.push(...rows);
    created.rowCount.value = rows.length;
    created.state.value = "done";
    return created;
  }, [columns, rows]);
  const [selection, setSelection] = useState<GridSelection | null>(null);
  const height = HEADER_HEIGHT + Math.min(rows.length, MAX_VISIBLE_GRID_ROWS) * ROW_HEIGHT + 2;
  return (
    <div style={{ height }} class="overflow-hidden border-t border-grid-line" data-testid="redis-reply-grid">
      <Grid
        resultTab={resultTab} selection={selection} onSelectionChange={setSelection} onHeaderSort={() => undefined}
        onToggleColumnFilter={() => undefined} onGridScroll={() => undefined} filterPopoverColumnIndex={null}
        filtersDisabled plainHeaders bottomClearance={0}
      />
    </div>
  );
}

function ReplyBody({ entry }: { entry: RedisOutputEntry }) {
  const [showRawJson, setShowRawJson] = useState(false);
  if (entry.status === "running") return <div class="px-3 pb-2 text-fg-muted">Running…</div>;
  if (entry.error !== undefined) {
    return <pre class="m-0 whitespace-pre-wrap px-3 pb-2 font-mono text-[12px] text-red-400" data-testid="redis-entry-error">{entry.error}</pre>;
  }
  const view = replyView(entry.reply ?? null, entry.command);
  switch (view.kind) {
    case "nil": return <pre class="m-0 px-3 pb-2 font-mono text-[12px] text-grid-null" data-testid="redis-entry-reply">(nil)</pre>;
    case "empty": return <pre class="m-0 px-3 pb-2 font-mono text-[12px] text-grid-null" data-testid="redis-entry-reply">{view.text}</pre>;
    case "error": return <pre class="m-0 whitespace-pre-wrap px-3 pb-2 font-mono text-[12px] text-red-400" data-testid="redis-entry-error">{view.message}</pre>;
    case "json": return <pre class="m-0 overflow-auto whitespace-pre px-3 pb-2 font-mono text-[12px] text-grid-text" data-testid="redis-entry-reply">{view.text}</pre>;
    case "grid": return <ReplyGrid columns={view.columns} rows={view.rows} />;
    case "text":
      return (
        <div class="px-3 pb-2">
          <pre class="m-0 whitespace-pre-wrap break-all font-mono text-[12px] text-grid-text" data-testid="redis-entry-reply">
            {view.prettyJson !== undefined && !showRawJson ? view.prettyJson : view.text}
          </pre>
          {view.prettyJson !== undefined && (
            <button class="mt-1 text-[11px] text-accent hover:underline" onClick={() => setShowRawJson(!showRawJson)}>
              {showRawJson ? "pretty" : "raw"}
            </button>
          )}
        </div>
      );
  }
}

/** The output of a Redis console: one entry per command (command, duration, reply), newest first. */
export function RedisOutput({ editorTab }: { editorTab: EditorTab }) {
  const state = redisConsoleFor(editorTab.id);
  const entries = state.entries.value;
  if (entries.length === 0) {
    return <div class="flex h-full items-center justify-center text-fg-muted" data-testid="redis-output-empty">Run a command to see its reply.</div>;
  }
  return (
    <div class="flex h-full flex-col" data-testid="redis-output">
      <div class="flex h-7 shrink-0 items-center border-b border-line bg-bg-0 px-3 text-fg-muted">
        <span>Output</span>
        <span class="flex-1" />
        <button class="btn !py-0" data-testid="redis-clear-output" onClick={() => clearRedisOutput(editorTab.id)}><Trash2 size={12} /> Clear</button>
      </div>
      <div class="min-h-0 flex-1 overflow-auto bg-grid-bg">
        {entries.map((entry) => (
          <div key={entry.id} class="border-b border-grid-line" data-testid="redis-entry" data-status={entry.status}>
            <div class="flex items-center gap-2 px-3 py-1">
              <span class="text-fg-muted">{`db${entry.database}>`}</span>
              <span class="min-w-0 flex-1 truncate font-mono text-[12px] text-fg" data-testid="redis-entry-command" title={entry.command}>{entry.command}</span>
              {entry.durationMs !== undefined && <span class="shrink-0 text-[11px] text-fg-muted">{`${entry.durationMs} ms`}</span>}
            </div>
            <ReplyBody entry={entry} />
          </div>
        ))}
      </div>
    </div>
  );
}
