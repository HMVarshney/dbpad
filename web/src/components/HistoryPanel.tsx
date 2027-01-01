import { useEffect, useState } from "preact/hooks";
import { fetchHistory } from "../api";
import { editorViewFor } from "../state/editorRegistry";
import { activeTab, historyVersion } from "../state/store";
import type { HistoryEntry } from "../types";

function insertAtEnd(statementText: string): void {
  const currentTab = activeTab();
  const editorView = currentTab ? editorViewFor(currentTab.id) : undefined;
  if (!editorView) return;
  const docLength = editorView.state.doc.length;
  const separator = docLength === 0 ? "" : "\n\n";
  const insertedText = separator + statementText;
  editorView.dispatch({
    changes: { from: docLength, insert: insertedText },
    selection: { anchor: docLength + insertedText.length },
    scrollIntoView: true,
  });
  editorView.focus();
}

export function HistoryPanel({ profileId }: { profileId: string }) {
  const [searchText, setSearchText] = useState("");
  const [currentProfileOnly, setCurrentProfileOnly] = useState(true);
  const [entries, setEntries] = useState<HistoryEntry[]>([]);
  const [errorMessage, setErrorMessage] = useState("");
  const refreshVersion = historyVersion.value;

  useEffect(() => {
    let cancelled = false;
    const timer = setTimeout(() => {
      fetchHistory(currentProfileOnly ? profileId : "", searchText)
        .then((fetchedEntries) => { if (!cancelled) { setEntries(fetchedEntries); setErrorMessage(""); } })
        .catch((requestError: Error) => { if (!cancelled) setErrorMessage(requestError.message); });
    }, 200);
    return () => { cancelled = true; clearTimeout(timer); };
  }, [searchText, currentProfileOnly, profileId, refreshVersion]);

  return (
    <aside class="pane ml-2 mt-10 flex w-80 shrink-0 flex-col overflow-hidden">
      <div class="space-y-1 border-b border-line p-2">
        <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
          placeholder="Search history…"
          value={searchText}
          onInput={(inputEvent) => setSearchText(inputEvent.currentTarget.value)}
          class="w-full rounded border border-control bg-field px-2 py-1 outline-none focus:border-accent focus:ring-1 focus:ring-accent"
        />
        <label class="flex items-center gap-1 text-fg-muted">
          <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
            type="checkbox"
            checked={currentProfileOnly}
            onChange={(changeEvent) => setCurrentProfileOnly(changeEvent.currentTarget.checked)}
          />
          Current profile only
        </label>
      </div>
      <div class="min-h-0 flex-1 overflow-y-auto">
        {errorMessage && <div class="p-2 text-danger">{errorMessage}</div>}
        {entries.map((historyEntry) => (
          <div
            key={historyEntry.id}
            class="cursor-pointer border-b border-line px-2 py-1.5 hover:bg-bg-3"
            title="Click to insert into the editor"
            onClick={() => insertAtEnd(historyEntry.statement)}
          >
            <div class="line-clamp-3 whitespace-pre-wrap break-all font-mono text-[11px]">{historyEntry.statement}</div>
            <div class={`mt-0.5 text-[10px] ${historyEntry.errorMessage ? "text-danger" : "text-fg-muted"}`}>
              {historyEntry.origin === "ai" && (
                <span class="mr-1 rounded bg-accent/15 px-1 font-semibold text-link" title="Run by an AI tool" data-testid="history-ai">AI</span>
              )}
              {new Date(historyEntry.startedAt).toLocaleString()} · {historyEntry.durationMs} ms
              {historyEntry.errorMessage ? ` · ${historyEntry.errorMessage}` : ` · ${historyEntry.rowsReturned} rows`}
            </div>
          </div>
        ))}
        {entries.length === 0 && !errorMessage && <div class="p-3 text-fg-muted">No history.</div>}
      </div>
    </aside>
  );
}
