/**
 * The AI chat panel. The server saves finished turns; here are the live transcripts and drafts, one session per chat.
 * Several chats can answer at once: each stream writes only to the session it was sent from.
 */
import { signal } from "@preact/signals";
import {
  ApiError, deleteChat, fetchChat, fetchChatModels, fetchChats, fetchChatStatus, saveChatKey, saveUseClaudeCode, stopChat, streamChatMessage,
  updateChat,
} from "../api";
import type { ChatModelChoice, ChatProviderModels, ChatStatus, ChatSummary } from "../types";
import { defaultChoice, providerHasKey, providerName } from "./chatList";
import { applyChatEvent, failTurn, newTurn, savedTurn, type ChatTurn } from "./chatTranscript";
import { partialNames, withPicked, keptMentions, type ChatMention, type MentionedTable } from "./chatMentions";
import { resolveMentions } from "./chatMentionSearch";
import { confirmDialog } from "./dialogs";
import { activeTab, historyOpen, historyVersion } from "./store";

export interface ChatSession {
  /** Stays the same for the life of the session; a new chat gets its `chatId` only once the server knows it. */
  key: string;
  chatId: string;
  title: string;
  /** undefined = not chosen: the default for a new chat applies. */
  choice: ChatModelChoice | undefined;
  turns: ChatTurn[];
  draft: string;
  /** Tables picked with #, for this draft and the one that comes back when a question fails. */
  mentions: ChatMention[];
  phase: "idle" | "running" | "stopping";
  load: "loading" | "loaded" | "failed";
  /** Why loading, stopping or changing the model failed. */
  errorMessage: string;
}

export const chatOpen = signal(false);
export const chatStatus = signal<ChatStatus | undefined>(undefined);
export const chatStatusError = signal("");
/** undefined until the first fetch answered. */
export const chatList = signal<ChatSummary[] | undefined>(undefined);
export const chatListError = signal("");
export const chatModels = signal<ChatProviderModels[]>([]);
export const chatModelsError = signal("");
export const chatView = signal<"chat" | "list">("chat");

let nextNumber = 1;

function emptySession(): ChatSession {
  return { key: `new-${nextNumber++}`, chatId: "", title: "", choice: undefined, turns: [], draft: "", mentions: [], phase: "idle", load: "loaded", errorMessage: "" };
}

const firstSession = emptySession();
export const chatSessions = signal<ReadonlyMap<string, ChatSession>>(new Map([[firstSession.key, firstSession]]));
export const activeSessionKey = signal(firstSession.key);

export function activeSession(): ChatSession {
  // the active key always names a session: removing the active one activates another first
  return chatSessions.value.get(activeSessionKey.value) ?? firstSession;
}

// the right side holds one panel: opening either closes the other
historyOpen.subscribe((isHistoryOpen) => { if (isHistoryOpen) chatOpen.value = false; });

export function toggleChat(): void {
  chatOpen.value = !chatOpen.peek();
  if (chatOpen.peek()) historyOpen.value = false;
}

function messageOf(requestError: unknown): string {
  return requestError instanceof Error ? requestError.message : String(requestError);
}

function sessionOf(sessionKey: string): ChatSession | undefined {
  return chatSessions.peek().get(sessionKey);
}

function putSession(session: ChatSession): void {
  chatSessions.value = new Map(chatSessions.peek()).set(session.key, session);
}

/** Does nothing when the session is gone (its chat was deleted). */
function changeSession(sessionKey: string, changes: Partial<ChatSession>): void {
  const session = sessionOf(sessionKey);
  if (session) putSession({ ...session, ...changes });
}

function changeTurn(sessionKey: string, turnKey: number, change: (turn: ChatTurn) => ChatTurn): void {
  const session = sessionOf(sessionKey);
  if (session) putSession({ ...session, turns: session.turns.map((turn) => (turn.key === turnKey ? change(turn) : turn)) });
}

function changeListEntry(chatId: string, changes: Partial<ChatSummary>): void {
  chatList.value = chatList.peek()?.map((chat) => (chat.id === chatId ? { ...chat, ...changes } : chat));
}

/** The provider and model a question of this chat is sent with. */
export function selectedChoice(session: ChatSession): ChatModelChoice {
  return session.choice ?? defaultChoice(chatList.value ?? [], chatStatus.value);
}

/** Whether any provider has a key: then the chat is usable. */
export function hasAnyChatKey(): boolean {
  return chatStatus.value?.providers.some((provider) => provider.hasKey) ?? false;
}

/** False when the chat's provider has no key (any more): nothing is sent until one is added or another model chosen. */
export function canAnswer(session: ChatSession): boolean {
  return providerHasKey(chatStatus.value?.providers ?? [], selectedChoice(session).provider);
}

export function setChatDraft(sessionKey: string, draft: string): void {
  changeSession(sessionKey, { draft });
}

/** Puts a table picked from the # list into the draft. */
export function pickMention(sessionKey: string, draft: string, text: string, table: MentionedTable): void {
  const session = sessionOf(sessionKey);
  if (session) changeSession(sessionKey, { draft, mentions: withPicked(session.draft, session.mentions, text, table) });
}

// ---------- status, key, models, list ----------

export async function loadChatStatus(): Promise<void> {
  chatStatusError.value = "";
  try {
    chatStatus.value = await fetchChatStatus();
  } catch (requestError) {
    chatStatusError.value = messageOf(requestError);
  }
}

let modelsRequestNumber = 0;

export async function loadChatModels(): Promise<void> {
  const requestNumber = ++modelsRequestNumber;
  chatModelsError.value = "";
  try {
    const providerModels = await fetchChatModels();
    // an answer from before a key changed must not replace a newer one
    if (requestNumber === modelsRequestNumber) chatModels.value = providerModels;
  } catch (requestError) {
    if (requestNumber === modelsRequestNumber) chatModelsError.value = messageOf(requestError);
  }
}

export async function loadChatList(): Promise<void> {
  try {
    chatList.value = await fetchChats();
    chatListError.value = "";
  } catch (requestError) {
    chatListError.value = messageOf(requestError);
  }
}

let resumed: Promise<void> | undefined;

/** The first time the panel can show chats: reads the list and reopens the chat used last. */
export function resumeLastChat(): Promise<void> {
  resumed ??= (async () => {
    await loadChatList();
    const lastChat = chatList.peek()?.[0];
    const current = sessionOf(activeSessionKey.peek());
    const untouched = current && !current.chatId && current.turns.length === 0 && current.draft === "";
    if (lastChat && untouched) await openChat(lastChat.id);
    // a list that could not be read is tried again the next time
    if (chatList.peek() === undefined) resumed = undefined;
  })();
  return resumed;
}

/** "" removes the provider's key. Throws ApiError when the key is not accepted. */
export async function setChatKey(provider: string, key: string): Promise<void> {
  await changeProvider(() => saveChatKey(provider, key));
}

/** Throws ApiError when Claude Code is missing or not signed in. */
export async function setUseClaudeCode(enabled: boolean, programPath?: string): Promise<void> {
  await changeProvider(() => saveUseClaudeCode(enabled, programPath));
}

async function changeProvider(saveChange: () => Promise<void>): Promise<void> {
  const wasUsable = hasAnyChatKey();
  await saveChange();
  modelsRequestNumber += 1;
  chatModels.value = [];
  chatModelsError.value = "";
  await loadChatStatus();
  // the first key makes the panel fetch the models; after any other change nothing else would.
  // Not awaited: the key is saved, and a slow provider must not keep the form waiting.
  if (wasUsable && hasAnyChatKey()) void loadChatModels();
}

export async function stopUsingClaudeCode(): Promise<void> {
  try {
    await setUseClaudeCode(false);
  } catch (requestError) {
    chatStatusError.value = messageOf(requestError);
  }
}

export async function removeChatKey(provider: string): Promise<void> {
  const name = providerName(chatStatus.peek()?.providers ?? [], provider);
  const confirmed = await confirmDialog({
    title: `Remove ${name} key`,
    message: `${name} models cannot be used until a key is added again.`,
    confirmLabel: "Remove",
    destructive: true,
  });
  if (!confirmed) return;
  try {
    await setChatKey(provider, "");
  } catch (requestError) {
    chatStatusError.value = messageOf(requestError);
  }
}

// ---------- opening, naming, deleting ----------

function activate(sessionKey: string): void {
  activeSessionKey.value = sessionKey;
  chatView.value = "chat";
}

/** Goes back to the unsaved chat if there is one, so its draft is not lost. */
export function startNewChat(): void {
  // an unsaved chat is not in the list: this is the only way back to what was typed in it
  const unsaved = [...chatSessions.peek().values()].filter((candidate) => !candidate.chatId && candidate.phase === "idle");
  const reused = unsaved.find((candidate) => candidate.draft !== "") ?? unsaved[0];
  const session = reused ? { ...reused, title: "", turns: [] } : emptySession();
  putSession(session);
  activate(session.key);
}

async function loadSession(sessionKey: string, chatId: string): Promise<void> {
  changeSession(sessionKey, { load: "loading", errorMessage: "" });
  try {
    const { chat, turns } = await fetchChat(chatId);
    changeSession(sessionKey, {
      title: chat.title, choice: chat.model ? { provider: chat.provider, model: chat.model } : undefined, load: "loaded", turns: turns.map((turn) => savedTurn(nextNumber++, turn)),
    });
  } catch (requestError) {
    changeSession(sessionKey, { load: "failed", errorMessage: messageOf(requestError) });
  }
}

export async function openChat(chatId: string): Promise<void> {
  const existing = [...chatSessions.peek().values()].find((session) => session.chatId === chatId);
  if (existing) {
    activate(existing.key);
    if (existing.load === "failed") await loadSession(existing.key, chatId);
    return;
  }
  const title = chatList.peek()?.find((chat) => chat.id === chatId)?.title ?? "";
  const session: ChatSession = { ...emptySession(), key: chatId, chatId, title, load: "loading" };
  putSession(session);
  activate(session.key);
  await loadSession(session.key, chatId);
}

/** "" keeps the old name. */
export async function renameChat(chatId: string, newTitle: string): Promise<void> {
  const title = newTitle.trim();
  if (!title) return;
  try {
    await updateChat(chatId, { title });
  } catch (requestError) {
    chatListError.value = messageOf(requestError);
    return;
  }
  changeListEntry(chatId, { title });
  for (const session of chatSessions.peek().values()) if (session.chatId === chatId) changeSession(session.key, { title });
  // the server may shorten a long title
  await loadChatList();
}

export async function setChatModel(sessionKey: string, choice: ChatModelChoice): Promise<void> {
  const session = sessionOf(sessionKey);
  if (!session || session.phase !== "idle") return;
  changeSession(sessionKey, { choice, errorMessage: "" });
  if (!session.chatId) return;
  try {
    await updateChat(session.chatId, choice);
    changeListEntry(session.chatId, choice);
  } catch (requestError) {
    // the next question carries the model anyway
    changeSession(sessionKey, { errorMessage: `Could not save the model: ${messageOf(requestError)}` });
  }
}

export async function removeChat(chatId: string): Promise<void> {
  const confirmed = await confirmDialog({
    title: "Delete chat",
    message: "Delete this chat? Its messages and the data it read are removed from this computer.",
    confirmLabel: "Delete",
    destructive: true,
  });
  if (!confirmed) return;
  try {
    await deleteChat(chatId);
  } catch (requestError) {
    // a chat that is already gone is what was asked for
    if (!(requestError instanceof ApiError && requestError.status === 404)) {
      chatListError.value = messageOf(requestError);
      return;
    }
  }
  chatList.value = chatList.peek()?.filter((chat) => chat.id !== chatId);
  const sessions = new Map(chatSessions.peek());
  for (const session of sessions.values()) {
    if (session.chatId !== chatId) continue;
    sessions.delete(session.key);
    runs.delete(session.key);
  }
  if (!sessions.has(activeSessionKey.peek())) {
    const replacement = emptySession();
    sessions.set(replacement.key, replacement);
    activeSessionKey.value = replacement.key;
  }
  chatSessions.value = sessions;
}

// ---------- asking ----------

interface ActiveRun {
  turnKey: number;
  /** The stream's first line arrived: the server knows the turn, so a stop can reach it. */
  started: boolean;
  stopRequested: boolean;
}

const runs = new Map<string, ActiveRun>();

/** A turn the UI lost track of must not keep running (the next message would get a 409). */
function abandonServerTurn(chatId: string | undefined): void {
  if (chatId) void stopChat(chatId).catch(() => undefined);
}

async function performTurn(sessionKey: string, run: ActiveRun, text: string, choice: ChatModelChoice): Promise<void> {
  const currentTab = activeTab();
  const picked = keptMentions(text, sessionOf(sessionKey)?.mentions ?? []);
  const mentions = partialNames(text, picked).length > 0 ? await resolveMentions(text, picked) : picked;
  const messageRequest = {
    conversationId: sessionOf(sessionKey)?.chatId ?? "", text, provider: choice.provider, model: choice.model,
    profileId: currentTab?.profileId ?? "", database: currentTab?.database ?? "", mentions,
  };
  const turnStatus = () => sessionOf(sessionKey)?.turns.find((turn) => turn.key === run.turnKey)?.status;
  try {
    await streamChatMessage(messageRequest, (chatEvent) => {
      if (chatEvent.type === "started") {
        run.started = true;
        changeSession(sessionKey, { chatId: chatEvent.conversationId, ...(chatEvent.title ? { title: chatEvent.title } : {}) });
        if (run.stopRequested) void sendStop(sessionKey, run);
        void loadChatList();
      }
      changeTurn(sessionKey, run.turnKey, (turn) => applyChatEvent(turn, chatEvent));
    });
    if (turnStatus() === "running") {
      abandonServerTurn(sessionOf(sessionKey)?.chatId);
      changeTurn(sessionKey, run.turnKey, (turn) => failTurn(turn, "The answer was cut off."));
    }
  } catch (requestError) {
    const status = requestError instanceof ApiError ? requestError.status : undefined;
    let errorMessage = messageOf(requestError);
    if (status === 404) {
      changeSession(sessionKey, { chatId: "" });
      errorMessage = `${errorMessage}. Send again to start a new chat.`;
    } else if (status === 409 || status === undefined) {
      abandonServerTurn(sessionOf(sessionKey)?.chatId);
    } else if (status === 400) {
      void loadChatStatus(); // the key may be gone
    }
    changeTurn(sessionKey, run.turnKey, (turn) => failTurn(turn, errorMessage));
  } finally {
    const session = sessionOf(sessionKey);
    if (session) {
      const notKept = turnStatus() === "failed" || turnStatus() === "stopped";
      runs.delete(sessionKey);
      putSession({ ...session, phase: "idle", errorMessage: "", draft: notKept && session.draft === "" ? text : session.draft });
      if (session.chatId) changeListEntry(session.chatId, { running: false });
    }
    historyVersion.value += 1;
    void loadChatList();
  }
}

/** Sends the session's draft. Resolves when the turn has ended. */
export function sendChatMessage(sessionKey: string): Promise<void> {
  const session = sessionOf(sessionKey);
  const text = session?.draft.trim();
  if (!session || !text || session.phase !== "idle" || session.load !== "loaded" || !canAnswer(session)) return Promise.resolve();
  const choice = selectedChoice(session);
  const turnKey = nextNumber++;
  const run: ActiveRun = { turnKey, started: false, stopRequested: false };
  runs.set(sessionKey, run);
  putSession({ ...session, choice, draft: "", phase: "running", errorMessage: "", turns: [...session.turns, newTurn(turnKey, text)] });
  return performTurn(sessionKey, run, text, choice);
}

async function sendStop(sessionKey: string, run: ActiveRun): Promise<void> {
  try {
    await stopChat(sessionOf(sessionKey)?.chatId ?? "");
  } catch (requestError) {
    if (runs.get(sessionKey) !== run) return;
    run.stopRequested = false;
    changeSession(sessionKey, { phase: "running", errorMessage: `Could not stop: ${messageOf(requestError)}` });
  }
}

/** Asks the server to stop; the turn ends with the stream's error line. Before `started`, the request waits for it. */
export async function stopChatTurn(sessionKey: string): Promise<void> {
  const run = runs.get(sessionKey);
  if (!run) return;
  run.stopRequested = true;
  changeSession(sessionKey, { phase: "stopping", errorMessage: "" });
  if (run.started) await sendStop(sessionKey, run);
}
