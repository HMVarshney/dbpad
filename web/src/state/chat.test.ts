import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatMessageRequest, ChatStreamEvent, ChatSummary } from "../types";

interface FakeStream {
  request: ChatMessageRequest;
  emit: (chatEvent: ChatStreamEvent) => void;
  end: () => void;
}

const server = vi.hoisted(() => ({
  streams: [] as unknown[],
  chats: [] as unknown[],
  savedTurns: [] as unknown[],
  calls: [] as unknown[][],
  modelsError: "",
  keyed: [] as string[],
  listErrors: {} as Record<string, string>,
}));

vi.mock("./store", async () => {
  const { signal } = await import("@preact/signals");
  return { activeTab: () => undefined, historyOpen: signal(false), historyVersion: signal(0) };
});
vi.mock("./chatMentionSearch", () => ({
  resolveMentions: (_draft: string, picked: object[]) => Promise.resolve([...picked, { text: "#part", tables: [], more: false }]),
}));
vi.mock("./dialogs", () => ({ confirmDialog: () => Promise.resolve(true) }));
vi.mock("../api", () => ({
  ApiError: class extends Error {},
  fetchChatStatus: () => Promise.resolve({
    providers: [
      { id: "anthropic", name: "Anthropic", hasKey: server.keyed.includes("anthropic"), usesKey: true },
      { id: "openai", name: "OpenAI", hasKey: server.keyed.includes("openai"), usesKey: true },
      { id: "claude-code", name: "Claude Code", hasKey: server.keyed.includes("claude-code"), usesKey: false },
    ],
    provider: server.keyed[0] ?? "", model: server.keyed[0] ? `${server.keyed[0]}-default` : "",
  }),
  fetchChats: () => Promise.resolve([...server.chats]),
  fetchChat: (chatId: string) => Promise.resolve({
    chat: (server.chats as ChatSummary[]).find((chat) => chat.id === chatId), turns: server.savedTurns,
  }),
  fetchChatModels: () => (server.modelsError
    ? Promise.reject(new Error(server.modelsError))
    : Promise.resolve(server.keyed.map((provider) => ({
      id: provider, name: provider, error: server.listErrors[provider] ?? "",
      models: server.listErrors[provider] ? [] : [{ id: `${provider}-new`, displayName: "New model" }],
    })))),
  saveChatKey: (provider: string, key: string) => {
    server.keyed = server.keyed.filter((keyed) => keyed !== provider).concat(key ? [provider] : []);
    return Promise.resolve();
  },
  saveUseClaudeCode: (enabled: boolean) => {
    server.keyed = server.keyed.filter((keyed) => keyed !== "claude-code").concat(enabled ? ["claude-code"] : []);
    return Promise.resolve();
  },
  updateChat: (chatId: string, changes: object) => { server.calls.push(["update", chatId, changes]); return Promise.resolve(); },
  deleteChat: (chatId: string) => { server.calls.push(["delete", chatId]); return Promise.resolve(); },
  stopChat: (chatId: string) => { server.calls.push(["stop", chatId]); return Promise.resolve(); },
  streamChatMessage: (request: ChatMessageRequest, emit: (chatEvent: ChatStreamEvent) => void) => new Promise<void>((resolve) => {
    server.streams.push({ request, emit, end: resolve });
  }),
}));

const chatSummary = (id: string, model: string, provider = "anthropic"): ChatSummary => ({ id, title: `Title ${id}`, provider, model, updatedAt: "2027-01-01T10:00:00Z", running: false });
const streamAt = (index: number) => server.streams[index] as FakeStream;

let chat: typeof import("./chat");

beforeEach(async () => {
  Object.assign(server, { streams: [], chats: [], savedTurns: [], calls: [], modelsError: "", keyed: ["anthropic", "openai"], listErrors: {} });
  vi.resetModules();
  chat = await import("./chat");
  await chat.loadChatStatus();
});

const sessionOf = (key: string) => chat.chatSessions.value.get(key)!;
const textOf = (key: string) => sessionOf(key).turns.flatMap((turn) => turn.parts.map((part) => (part.kind === "text" ? part.text : part.toolCall.id)));

function send(question: string): { key: string; ended: Promise<void> } {
  const key = chat.activeSessionKey.value;
  chat.setChatDraft(key, question);
  return { key, ended: chat.sendChatMessage(key) };
}

describe("several chats", () => {
  it("keeps two running chats apart when their events interleave", async () => {
    const first = send("first question");
    streamAt(0).emit({ type: "started", conversationId: "a", title: "first question" });
    chat.startNewChat();
    expect(chat.activeSessionKey.value).not.toBe(first.key);
    const second = send("second question");
    streamAt(1).emit({ type: "started", conversationId: "b", title: "second question" });

    streamAt(0).emit({ type: "text", text: "one " });
    streamAt(1).emit({ type: "text", text: "two " });
    streamAt(1).emit({ type: "tool", id: "t1", name: "run_query", sql: "select 2" });
    streamAt(0).emit({ type: "text", text: "more" });
    expect(textOf(first.key)).toEqual(["one more"]);
    expect(textOf(second.key)).toEqual(["two ", "t1"]);

    chat.setChatDraft(first.key, "draft of the first");
    streamAt(1).emit({ type: "done" });
    streamAt(1).end();
    await second.ended;
    expect([sessionOf(first.key).phase, sessionOf(second.key).phase]).toEqual(["running", "idle"]);
    expect([sessionOf(first.key).draft, sessionOf(second.key).draft]).toEqual(["draft of the first", ""]);
    streamAt(0).emit({ type: "done" });
    streamAt(0).end();
    await first.ended;
  });

  it("stops only the chat asked to", async () => {
    const first = send("first");
    streamAt(0).emit({ type: "started", conversationId: "a" });
    chat.startNewChat();
    send("second");
    streamAt(1).emit({ type: "started", conversationId: "b" });
    await chat.stopChatTurn(first.key);
    expect(server.calls).toEqual([["stop", "a"]]);
  });

  it("drops a deleted running chat and ignores what its stream still says", async () => {
    server.chats = [chatSummary("a", "model-x")];
    const running = send("question");
    streamAt(0).emit({ type: "started", conversationId: "a" });
    await chat.removeChat("a");
    expect(server.calls).toEqual([["delete", "a"]]);
    expect(chat.chatSessions.value.has(running.key)).toBe(false);
    expect(chat.activeSession().turns).toEqual([]);
    server.chats = [];
    streamAt(0).emit({ type: "error", message: "Stopped.", stopped: true });
    streamAt(0).end();
    await running.ended;
    expect(chat.chatSessions.value.size).toBe(1);
    expect(chat.activeSession().draft).toBe("");
  });

  it("reopens the last chat from its saved turns", async () => {
    server.chats = [chatSummary("a", "model-x"), chatSummary("b", "model-y")];
    server.savedTurns = [{
      text: "saved question",
      events: [
        { type: "text", text: "Looking." }, { type: "tool", id: "t1", name: "run_query", connection: "Orders", sql: "select 1" },
        { type: "toolResult", id: "t1", rows: 4 }, { type: "text", text: "Four." }, { type: "done" },
      ],
    }];
    await chat.resumeLastChat();
    const session = chat.activeSession();
    expect([session.chatId, session.title, session.choice?.model, session.load]).toEqual(["a", "Title a", "model-x", "loaded"]);
    expect(session.turns.map((turn) => [turn.userText, turn.status, turn.parts.length])).toEqual([["saved question", "done", 3]]);
    const followUp = send("and now");
    expect([streamAt(0).request.conversationId, ...sentChoice(0)]).toEqual(["a", "anthropic", "model-x"]);
    streamAt(0).end();
    await followUp.ended;
  });

  it("does not lose the question of a new chat that failed before it was saved", async () => {
    server.chats = [chatSummary("a", "model-x")];
    const failed = send("never arrived");
    streamAt(0).end();
    await failed.ended;
    await chat.openChat("a");
    chat.startNewChat();
    expect([chat.activeSession().chatId, chat.activeSession().draft, chat.activeSession().turns]).toEqual(["", "never arrived", []]);
  });

  it("renames a chat", async () => {
    server.chats = [chatSummary("a", "model-x")];
    await chat.resumeLastChat();
    await chat.renameChat("a", "  Orders  ");
    await chat.renameChat("a", "   ");
    expect(server.calls).toEqual([["update", "a", { title: "Orders" }]]);
    expect(chat.activeSession().title).toBe("Orders");
  });
});

const choiceOf = (key: string) => chat.selectedChoice(sessionOf(key));
const sentChoice = (index: number) => [streamAt(index).request.provider, streamAt(index).request.model];

describe("model", () => {
  it("starts a new chat with the last chat's model, else the server's default", async () => {
    expect(chat.selectedChoice(chat.activeSession())).toEqual({ provider: "anthropic", model: "anthropic-default" });
    server.chats = [chatSummary("a", "model-x", "openai")];
    await chat.loadChatList();
    expect(chat.selectedChoice(chat.activeSession())).toEqual({ provider: "openai", model: "model-x" });
  });

  it("sends provider and model after a switch mid-chat, and saves both", async () => {
    server.chats = [chatSummary("a", "model-x")];
    await chat.resumeLastChat();
    await chat.setChatModel(chat.activeSessionKey.value, { provider: "openai", model: "openai-new" });
    expect(server.calls).toEqual([["update", "a", { provider: "openai", model: "openai-new" }]]);
    const question = send("q");
    expect(sentChoice(0)).toEqual(["openai", "openai-new"]);
    await chat.setChatModel(question.key, { provider: "anthropic", model: "other" });
    expect(choiceOf(question.key).model).toBe("openai-new");
    streamAt(0).end();
    await question.ended;
  });

  it("works with only an OpenAI key", async () => {
    server.keyed = ["openai"];
    await chat.loadChatStatus();
    const question = send("q");
    expect(sentChoice(0)).toEqual(["openai", "openai-default"]);
    streamAt(0).end();
    await question.ended;
  });

  it("keeps the other provider usable when one list fails", async () => {
    server.listErrors = { openai: "cannot be reached" };
    await chat.loadChatModels();
    expect(chat.chatModels.value.map((group) => [group.id, group.models.length, group.error]))
      .toEqual([["anthropic", 1, ""], ["openai", 0, "cannot be reached"]]);
    expect(chat.canAnswer(chat.activeSession())).toBe(true);
  });

  it("can still send when no list can be fetched", async () => {
    server.modelsError = "cannot be reached";
    await chat.loadChatModels();
    expect(chat.chatModelsError.value).toBe("cannot be reached");
    const question = send("q");
    expect(sentChoice(0)).toEqual(["anthropic", "anthropic-default"]);
    streamAt(0).end();
    await question.ended;
  });

  it("does not send a saved chat whose provider has no key, until the key or the model changes", async () => {
    server.chats = [chatSummary("a", "model-x", "openai")];
    await chat.resumeLastChat();
    await chat.removeChatKey("openai");
    expect(chat.hasAnyChatKey()).toBe(true);
    await vi.waitFor(() => expect(chat.chatModels.value.map((group) => group.id)).toEqual(["anthropic"]));
    const blocked = send("q");
    await blocked.ended;
    expect([server.streams.length, sessionOf(blocked.key).draft, choiceOf(blocked.key).model]).toEqual([0, "q", "model-x"]);
    await chat.setChatKey("openai", "example-key");
    expect(chat.canAnswer(sessionOf(blocked.key))).toBe(true);
    await chat.removeChatKey("openai");
    await chat.setChatModel(blocked.key, { provider: "anthropic", model: "anthropic-new" });
    const question = send("q");
    expect(sentChoice(0)).toEqual(["anthropic", "anthropic-new"]);
    streamAt(0).end();
    await question.ended;
  });
});

describe("Claude Code", () => {
  it("is usable without a key once it is turned on", async () => {
    server.keyed = [];
    await chat.loadChatStatus();
    expect(chat.hasAnyChatKey()).toBe(false);
    await chat.setUseClaudeCode(true);
    expect(chat.hasAnyChatKey()).toBe(true);
    expect(chat.selectedChoice(chat.activeSession())).toEqual({ provider: "claude-code", model: "claude-code-default" });
    await chat.stopUsingClaudeCode();
    expect(chat.canAnswer(chat.activeSession())).toBe(false);
  });
});

describe("# mentions", () => {
  const orders = { profileId: "pg", database: "app", schema: "public", name: "orders" };

  it("sends picked tables, keeps them when the question fails, and looks up the rest", async () => {
    const key = chat.activeSessionKey.value;
    chat.setChatDraft(key, "count #or");
    chat.pickMention(key, "count #public.orders ", "#public.orders", orders);
    const first = chat.sendChatMessage(key);
    expect(streamAt(0).request.mentions).toEqual([{ text: "#public.orders", tables: [orders], more: false }]);
    streamAt(0).emit({ type: "error", message: "overloaded", stopped: false });
    streamAt(0).end();
    await first;
    expect(sessionOf(key).draft).toBe("count #public.orders");

    chat.setChatDraft(key, "count #public.orders and #part");
    const second = chat.sendChatMessage(key);
    await vi.waitFor(() => expect(server.streams).toHaveLength(2));
    expect(streamAt(1).request.mentions.map((mention) => mention.text)).toEqual(["#public.orders", "#part"]);
    streamAt(1).end();
    await second;
  });
});
