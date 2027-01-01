import { LoaderCircle, Pencil, Trash2 } from "lucide-preact";
import { useEffect, useState } from "preact/hooks";
import {
  activeSession, chatList, chatListError, chatSessions, loadChatList, openChat, removeChat, renameChat,
} from "../../state/chat";
import { relativeDate } from "../../state/chatList";
import type { ChatSummary } from "../../types";
import { INPUT_CLASS } from "../formControls";

function ChatRow({ chat, running, current }: { chat: ChatSummary; running: boolean; current: boolean }) {
  /** undefined = not renaming. */
  const [newTitle, setNewTitle] = useState<string | undefined>(undefined);
  const commitRename = () => {
    if (newTitle !== undefined && newTitle !== chat.title) void renameChat(chat.id, newTitle);
    setNewTitle(undefined);
  };
  return (
    <div class={`flex items-center gap-1 border-b border-line px-2 py-1.5 ${current ? "bg-bg-3" : "hover:bg-bg-3"}`} data-testid="chat-list-row">
      {newTitle === undefined ? (
        <button type="button" class="min-w-0 flex-1 text-left" data-testid="chat-list-open" onClick={() => void openChat(chat.id)}>
          <span class="block truncate">{chat.title || "Untitled"}</span>
          <span class="flex items-center gap-1 text-[11px] text-fg-muted">
            {running && <LoaderCircle size={11} class="animate-spin text-link" aria-label="Running" />}
            {running ? "Running" : relativeDate(chat.updatedAt, new Date())}
          </span>
        </button>
      ) : (
        <input
          ref={(inputElement) => inputElement?.focus()} class={`${INPUT_CLASS} min-w-0 flex-1`} aria-label="Chat name"
          data-testid="chat-rename-input" value={newTitle}
          onInput={(inputEvent) => setNewTitle(inputEvent.currentTarget.value)}
          onBlur={() => setNewTitle(undefined)}
          onKeyDown={(keyboardEvent) => {
            if (keyboardEvent.isComposing || keyboardEvent.keyCode === 229) return;
            if (keyboardEvent.key === "Escape") setNewTitle(undefined);
            if (keyboardEvent.key === "Enter") commitRename();
          }}
        />
      )}
      <button type="button" class="grid-tool" aria-label="Rename chat" title="Rename" onClick={() => setNewTitle(chat.title)}>
        <Pencil size={13} />
      </button>
      <button type="button" class="grid-tool" aria-label="Delete chat" title="Delete" onClick={() => void removeChat(chat.id)}>
        <Trash2 size={13} />
      </button>
    </div>
  );
}

export function ChatList() {
  const chats = chatList.value;
  const sessions = [...chatSessions.value.values()];
  const currentChatId = activeSession().chatId;
  useEffect(() => { void loadChatList(); }, []);
  return (
    <div class="min-h-0 flex-1 overflow-y-auto" data-testid="chat-list">
      {chatListError.value && (
        <div class="flex items-center gap-2 p-2">
          <span class="min-w-0 break-words text-danger" role="alert">{chatListError.value}</span>
          <button type="button" class="btn-secondary ml-auto" onClick={() => void loadChatList()}>Retry</button>
        </div>
      )}
      {chats?.map((chat) => {
        // what this window is running is newer than what the list said
        const session = sessions.find((candidate) => candidate.chatId === chat.id);
        const running = (session !== undefined && session.phase !== "idle") || chat.running;
        return <ChatRow key={chat.id} chat={chat} running={running} current={chat.id === currentChatId} />;
      })}
      {chats?.length === 0 && <div class="p-3 text-fg-muted">No saved chats.</div>}
    </div>
  );
}
