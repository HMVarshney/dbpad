import { KeyRound, List, LoaderCircle, SquarePen, X } from "lucide-preact";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import {
  activeSession, chatList, chatListError, chatOpen, chatSessions, chatStatus, chatStatusError, chatView,
  hasAnyChatKey, loadChatModels, loadChatStatus, openChat, removeChatKey, resumeLastChat, startNewChat, stopUsingClaudeCode,
} from "../../state/chat";
import { aiConnections } from "../../state/chatConsole";
import { chatPanelWidth } from "../../state/layout";
import { profiles } from "../../state/store";
import { showButtonMenu } from "../explorer/ContextMenu";
import { ChatKeyForm } from "./ChatKeyForm";
import { ChatList } from "./ChatList";
import { ChatTurnView } from "./ChatTurnView";
import { Composer } from "./Composer";

/** How close to the bottom still counts as following the answer. */
const FOLLOW_DISTANCE = 48;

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
