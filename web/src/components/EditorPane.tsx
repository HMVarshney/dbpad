import { useRef, useState } from "preact/hooks";
import { X } from "lucide-preact";
import { consoleLoadStates, consoleSaveStatuses, retryLoadConsole } from "../state/consoles";
import { findProfile, runtimeFor, type EditorTab } from "../state/store";
import { Editor } from "./Editor";
import { RedisOutput, RedisToolbar } from "./redis/RedisConsole";
import { ResultsPanel } from "./ResultsPanel";
import { Splitter } from "./Splitter";
import { Toolbar } from "./Toolbar";

const MIN_PANE_HEIGHT = 80;
/** Until the splitter is dragged, the editor and the results share the space equally (1 : 1). */
const DEFAULT_EDITOR_FLEX = "1 1 0";

/** One editor tab: toolbar, editor, resizable split, results. Inactive panes stay mounted but hidden. */
export function EditorPane({ editorTab, active }: { editorTab: EditorTab; active: boolean }) {
  // null = the default 1:1 split; the first drag switches to a fixed pixel height
  const [editorHeight, setEditorHeight] = useState<number | null>(null);
  const editorBoxRef = useRef<HTMLDivElement>(null);
  const profileKind = findProfile(editorTab.profileId)?.kind ?? "postgres";
  // a restored console shows its toolbar only once its text arrived from the server
  if (editorTab.consoleId && consoleSaveStatuses.value[editorTab.id] === undefined) {
    const loadFailed = consoleLoadStates.value[editorTab.id] === "error";
    return (
      <div class="min-h-0 flex-1 flex-col items-center justify-center gap-2 text-fg-muted" style={{ display: active ? "flex" : "none" }} data-testid="console-loading">
        {loadFailed ? (
          <>
            <span>Could not load {editorTab.title}.</span>
            <button class="btn" onClick={() => void retryLoadConsole(editorTab)}>Retry</button>
          </>
        ) : <span>Loading {editorTab.title}…</span>}
      </div>
    );
  }
  return (
    <div class="min-h-0 flex-1 flex-col" style={{ display: active ? "flex" : "none" }}>
      <div class={`pane flex flex-col ${editorHeight === null ? "min-h-0" : "shrink-0"}`} style={editorHeight === null ? { flex: DEFAULT_EDITOR_FLEX } : undefined}>
      {profileKind === "redis" ? <RedisToolbar editorTab={editorTab} active={active} /> : <Toolbar editorTab={editorTab} active={active} />}
      {runtimeFor(editorTab.id).transactionNotice.value && (
        <div
          class="flex shrink-0 items-center gap-2 border-b border-warning/50 bg-warning/20 px-3 py-1.5 font-medium text-warning"
          data-testid="transaction-banner"
        >
          <span class="flex-1">
            Edits applied inside your open transaction — run COMMIT to keep them or ROLLBACK to discard.
          </span>
          <button
            class="btn !p-0.5"
            aria-label="Dismiss"
            onClick={() => { runtimeFor(editorTab.id).transactionNotice.value = false; }}
          >
            <X size={14} />
          </button>
        </div>
      )}
      {runtimeFor(editorTab.id).settingsChangedNotice.value && (
        <div
          class="flex shrink-0 items-center gap-2 border-b border-line bg-bg-2 px-3 py-1 text-fg-muted"
          data-testid="settings-changed-banner"
        >
          <span class="flex-1">Connection settings changed — session restarted.</span>
          <button
            class="btn !p-0.5"
            aria-label="Dismiss"
            onClick={() => { runtimeFor(editorTab.id).settingsChangedNotice.value = false; }}
          >
            <X size={14} />
          </button>
        </div>
      )}
      <div
        ref={editorBoxRef} class={`overflow-hidden rounded-b-xl ${editorHeight === null ? "min-h-0" : "shrink-0"}`}
        style={editorHeight === null ? { flex: DEFAULT_EDITOR_FLEX, minHeight: MIN_PANE_HEIGHT } : { height: editorHeight }}
      >
        <Editor editorTab={editorTab} profileKind={profileKind} active={active} />
      </div>
      </div>
      <Splitter
        onDrag={(deltaY) => setEditorHeight((previousHeight) => (
          Math.max(MIN_PANE_HEIGHT, (previousHeight ?? editorBoxRef.current?.getBoundingClientRect().height ?? 280) + deltaY)
        ))}
      />
      <div class="pane min-h-0 overflow-hidden" style={{ flex: editorHeight === null ? "1 1 0" : "1 1 0%", minHeight: MIN_PANE_HEIGHT }}>
        {profileKind === "redis" ? <RedisOutput editorTab={editorTab} /> : <ResultsPanel editorTab={editorTab} />}
      </div>
    </div>
  );
}
