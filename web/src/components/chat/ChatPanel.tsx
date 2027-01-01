import { KeyRound, List, LoaderCircle, Send, Square, SquarePen, X } from "lucide-preact";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import {
  activeSession, canAnswer, chatList, chatListError, chatOpen, chatSessions, chatStatus, chatStatusError, chatView,
  hasAnyChatKey, loadChatModels, loadChatStatus, openChat, removeChatKey, resumeLastChat, sendChatMessage, setChatDraft, startNewChat, stopChatTurn, stopUsingClaudeCode,
  type ChatSession,
} from "../../state/chat";
import { aiConnections } from "../../state/chatConsole";
import { chatPanelWidth } from "../../state/layout";
import { profiles } from "../../state/store";
import { showButtonMenu } from "../explorer/ContextMenu";
import { INPUT_CLASS } from "../formControls";
import { ChatKeyForm } from "./ChatKeyForm";
import { ChatList } from "./ChatList";
import { ChatTurnView } from "./ChatTurnView";
import { ModelSelect } from "./ModelSelect";

/** How close to the bottom still counts as following the answer. */
const FOLLOW_DISTANCE = 48;

function Composer({ session, onSend }: { session: ChatSession; onSend: () => void }) {
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  useEffect(() => textareaRef.current?.focus(), [session.key]);
  const send = () => {
    if (session.phase !== "idle" || !canAnswer(session)) return;
    onSend();
    void sendChatMessage(session.key);
  };
  return (
    <div class="space-y-1 border-t border-line p-2">
      {session.errorMessage && session.load === "loaded" && <div class="text-[12px] text-danger" role="alert">{session.errorMessage}</div>}
      <textarea
        ref={textareaRef} rows={3} class={`${INPUT_CLASS} block resize-none`} placeholder="Ask about your data…"
        aria-label="Message" data-testid="chat-input" value={session.draft}
        onInput={(inputEvent) => setChatDraft(session.key, inputEvent.currentTarget.value)}
        onKeyDown={(keyboardEvent) => {
          if (keyboardEvent.key !== "Enter" || keyboardEvent.shiftKey) return;
          // Enter that commits an input method composition (WebKit reports it as key code 229)
          if (keyboardEvent.isComposing || keyboardEvent.keyCode === 229) return;
          keyboardEvent.preventDefault();
          send();
        }}
      />
      <div class="flex items-start justify-between gap-2">
        <ModelSelect session={session} />
        {session.phase === "idle" ? (
          <button
            type="button" class="btn-primary" data-testid="chat-send" onClick={send}
            disabled={!session.draft.trim() || session.load !== "loaded" || !canAnswer(session)}
          >
            <Send size={13} /> Send
          </button>
        ) : (
          <button
            type="button" class="btn-secondary" data-testid="chat-stop" disabled={session.phase === "stopping"}
            onClick={() => void stopChatTurn(session.key)}
          >
            <Square size={13} /> {session.phase === "stopping" ? "Stopping…" : "Stop"}
          </button>
        )}
      </div>
    </div>
  );
}

export function ChatPanel() {
  /** The provider whose key is being added or replaced from the menu. */
  const [editedProvider, setEditedProvider] = useState<string | undefined>(undefined);
  const scrollRef = useRef<HTMLDivElement>(null);
  const followingRef = useRef(true);
  const shownSessionRef = useRef("");
  const status = chatStatus.value;
  const session = activeSession();
  const connections = aiConnections(profiles.value);
  const sessions = [...chatSessions.value.values()];
  const anyRunning = sessions.some((candidate) => candidate.phase !== "idle");
  const otherRunning = sessions.some((candidate) => candidate.phase !== "idle" && candidate.key !== session.key);

  useEffect(() => { void loadChatStatus(); }, []);
  const usable = hasAnyChatKey();
  useEffect(() => {
    if (!usable) return;
    void resumeLastChat();
    void loadChatModels();
  }, [usable]);

  useLayoutEffect(() => {
    const scrollArea = scrollRef.current;
    if (shownSessionRef.current !== session.key) followingRef.current = true;
    shownSessionRef.current = session.key;
    if (scrollArea && followingRef.current) scrollArea.scrollTop = scrollArea.scrollHeight;
  });

  const showKeyForm = status !== undefined && (!usable || editedProvider !== undefined);
  const ready = status !== undefined && !showKeyForm;
  const resuming = chatList.value === undefined && !chatListError.value;
  const listShown = ready && chatView.value === "list";
  return (
    <aside class="pane mt-10 flex min-w-[320px] max-w-[60vw] shrink flex-col overflow-hidden" style={{ width: chatPanelWidth.value }} data-testid="chat-panel">
      <div class="flex items-center gap-1 border-b border-line py-1 pl-3 pr-1">
        <span class="mr-auto min-w-0 truncate font-semibold" data-testid="chat-title">{listShown ? "Chats" : session.title || "New chat"}</span>
        {ready && (
          <>
            <button
              type="button" class={`btn ${listShown ? "!bg-bg-3" : ""}`} aria-label="Chats" aria-pressed={listShown} title="Chats"
              data-testid="chat-list-toggle" onClick={() => { chatView.value = listShown ? "chat" : "list"; }}
            >
              {otherRunning ? <LoaderCircle size={13} class="animate-spin text-link" /> : <List size={13} />}
            </button>
            <button type="button" class="btn" aria-label="New chat" title="New chat" data-testid="chat-new" onClick={startNewChat}>
              <SquarePen size={13} />
            </button>
          </>
        )}
        {status && usable && (
          <button
            type="button" class="btn" aria-label="AI providers" title="AI providers" data-testid="chat-key-menu" disabled={anyRunning}
            onClick={(mouseEvent) => showButtonMenu(mouseEvent, status.providers.flatMap((provider, providerIndex) => {
              const separatorBefore = providerIndex > 0;
              if (!provider.usesKey) {
                return [provider.hasKey
                  ? { label: `Stop using ${provider.name}`, separatorBefore, onSelect: () => { setEditedProvider(undefined); void stopUsingClaudeCode(); } }
                  : { label: `Use ${provider.name}…`, separatorBefore, onSelect: () => setEditedProvider(provider.id) }];
              }
              if (!provider.hasKey) {
                return [{ label: `Add ${provider.name} key…`, separatorBefore, onSelect: () => setEditedProvider(provider.id) }];
              }
              return [
                { label: `Replace ${provider.name} key…`, separatorBefore, onSelect: () => setEditedProvider(provider.id) },
                { label: `Remove ${provider.name} key`, onSelect: () => { setEditedProvider(undefined); void removeChatKey(provider.id); } },
              ];
            }))}
          ><KeyRound size={13} /></button>
        )}
        <button type="button" class="btn" aria-label="Close chat" title="Close" onClick={() => { chatOpen.value = false; }}><X size={14} /></button>
      </div>
      {chatStatusError.value && (
        <div class="flex items-center gap-2 p-3">
          <span class="min-w-0 break-words text-danger" role="alert">{chatStatusError.value}</span>
          <button type="button" class="btn-secondary ml-auto" onClick={() => void loadChatStatus()}>Retry</button>
        </div>
      )}
      {showKeyForm && (
        <ChatKeyForm key={editedProvider ?? ""} fixedProvider={usable ? editedProvider : undefined} onDone={() => setEditedProvider(undefined)} />
      )}
      {status === undefined && !chatStatusError.value && <div class="p-3 text-fg-muted">Loading…</div>}
      {listShown && <ChatList />}
      {ready && !listShown && resuming && <div class="p-3 text-fg-muted">Loading…</div>}
      {ready && !listShown && !resuming && (
        <>
          <div
            ref={scrollRef} class="min-h-0 flex-1 select-text space-y-4 overflow-y-auto p-3" data-testid="chat-transcript"
            onScroll={(scrollEvent) => {
              const scrollArea = scrollEvent.currentTarget;
              followingRef.current = scrollArea.scrollHeight - scrollArea.scrollTop - scrollArea.clientHeight <= FOLLOW_DISTANCE;
            }}
          >
            {session.turns.map((turn) => <ChatTurnView key={turn.key} turn={turn} />)}
            {session.load === "loading" && <div class="text-fg-muted">Loading…</div>}
            {session.load === "failed" && (
              <div class="flex items-center gap-2">
                <span class="min-w-0 break-words text-danger" role="alert">{session.errorMessage}</span>
                <button type="button" class="btn-secondary ml-auto" onClick={() => void openChat(session.chatId)}>Retry</button>
              </div>
            )}
            {session.load === "loaded" && session.turns.length === 0 && connections.length > 0 && (
              <div class="text-fg-muted" data-testid="chat-empty">Ask about: {connections.map((connection) => connection.name).join(", ")}</div>
            )}
            {connections.length === 0 && (
              <div class="text-fg-muted" data-testid="chat-no-connections">
                No connection has AI access. Edit a connection and turn on AI access.
              </div>
            )}
          </div>
          {(connections.length > 0 || session.phase !== "idle") && (
            <Composer session={session} onSend={() => { followingRef.current = true; }} />
          )}
        </>
      )}
    </aside>
  );
}
