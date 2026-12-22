import { useState } from "preact/hooks";
import { Check, Copy, Pencil } from "lucide-preact";
import { copyText } from "../../state/explorer";
import { isReadOnlyRedisTab, REDIS_STRING_LIMIT_BYTES, redisKeyStateFor, stringIsEditable } from "../../state/redisKeyTab";
import type { EditorTab } from "../../state/store";
import { formatBytes, hexDump, prettyJsonOf } from "./redisValues";

type ViewMode = "pretty" | "raw" | "hex";

/** The value of a string key: pretty JSON when it parses, raw text, hex; Edit turns it into a textarea (a pending `SET`). */
export function RedisStringPanel({ editorTab }: { editorTab: EditorTab }) {
  const state = redisKeyStateFor(editorTab.id);
  const loadedValue = state.stringValue.value ?? "";
  const draft = state.stringDraft.value;
  const shownValue = draft ?? loadedValue;
  const truncated = state.stringTruncated.value;
  const readOnly = isReadOnlyRedisTab(editorTab);
  const prettyJson = prettyJsonOf(shownValue);
  const [requestedMode, setRequestedMode] = useState<ViewMode>("pretty");
  const mode: ViewMode = requestedMode === "pretty" && prettyJson === undefined ? "raw" : requestedMode;
  const [editingText, setEditingText] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const editable = stringIsEditable(state) && !readOnly;
  const length = state.detail.value?.length ?? shownValue.length;

  const editDisabledReason = readOnly ? "This connection is read-only"
    : truncated ? "The value is longer than 1 MiB: only its start is loaded, editing would overwrite the rest"
      : !editable ? "Binary data cannot be edited as text" : undefined;

  const finishEditing = () => {
    if (editingText === null) return;
    state.stringDraft.value = editingText === loadedValue ? undefined : editingText;
    setEditingText(null);
  };
  const copy = async () => {
    await copyText(shownValue);
    setCopied(true);
    setTimeout(() => setCopied(false), 1200);
  };
  const modeButtonClass = (candidate: ViewMode) => `rounded px-2 py-0.5 text-[12px] ${mode === candidate ? "bg-bg-3 text-fg" : "text-fg-muted hover:text-fg"}`;

  return (
    <div class="flex min-h-0 flex-1 flex-col bg-grid-bg" data-testid="redis-string-panel">
      <div class="flex h-8 shrink-0 items-center gap-1 border-b border-grid-line bg-bg-1 px-2">
        {prettyJson !== undefined && <button class={modeButtonClass("pretty")} data-testid="redis-view-pretty" onClick={() => setRequestedMode("pretty")}>Pretty</button>}
        <button class={modeButtonClass("raw")} data-testid="redis-view-raw" onClick={() => setRequestedMode("raw")}>Raw</button>
        <button class={modeButtonClass("hex")} data-testid="redis-view-hex" onClick={() => setRequestedMode("hex")}>Hex</button>
        {draft !== undefined && <span class="ml-2 rounded bg-grid-updated px-1.5 text-[11px] text-fg" data-testid="redis-string-modified">modified</span>}
        <span class="flex-1" />
        <button class="btn" data-testid="redis-string-copy" onClick={() => void copy()}>
          {copied ? <Check size={13} /> : <Copy size={13} />} Copy
        </button>
        {!readOnly && editingText === null && (
          <button
            class="btn" data-testid="redis-string-edit" disabled={!editable} title={editDisabledReason ?? "Edit the value"}
            onClick={() => setEditingText(shownValue)}
          ><Pencil size={13} /> Edit</button>
        )}
        {editingText !== null && (
          <>
            <button class="btn" data-testid="redis-string-cancel" onClick={() => setEditingText(null)}>Cancel</button>
            <button class="btn !bg-accent !text-white" data-testid="redis-string-done" onClick={finishEditing}>Done</button>
          </>
        )}
      </div>
      {truncated && (
        <div class="shrink-0 border-b border-yellow-600/60 bg-yellow-500/10 px-3 py-1 text-[12px] text-yellow-300" data-testid="redis-string-truncated">
          {`Showing the first ${formatBytes(REDIS_STRING_LIMIT_BYTES)} of ${formatBytes(length)}. This value is read-only here.`}
        </div>
      )}
      {editingText !== null ? (
        <textarea
          ref={(textAreaElement) => textAreaElement?.focus()}
          data-testid="redis-string-textarea" autoCapitalize="off" autoCorrect="off" spellcheck={false}
          class="m-0 min-h-0 flex-1 resize-none border-0 bg-grid-bg p-2 font-mono text-[13px] text-grid-text outline-none"
          value={editingText} onInput={(inputEvent) => setEditingText(inputEvent.currentTarget.value)}
        />
      ) : (
        <pre class="m-0 min-h-0 flex-1 overflow-auto whitespace-pre-wrap break-all p-2 font-mono text-[13px] text-grid-text" data-testid="redis-string-value">
          {mode === "pretty" && prettyJson !== undefined ? prettyJson : mode === "hex" ? hexDump(shownValue) : shownValue}
        </pre>
      )}
    </div>
  );
}
