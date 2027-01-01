// The AI chat routes of the mock: a scripted answer, no model. Used with `--seed --ai` (AI access on Local PG,
// ClickHouse and Prod RW). The question decides what happens: a key starting "bad" is rejected; a question containing
// "fail" ends in an error line, "drop" ends the stream without a final line, "slow" waits 3 s before each step.
// Chats are "saved" in memory like the server does: only turns that end with "done". GET /dev/chat-log lists the requests,
// /dev/chat-reset forgets the chats and the key, /dev/chat-fail-models?times=N makes the next N model listings fail.
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const PROVIDERS = [
  { id: "claude-code", name: "Claude Code", models: [{ id: "default", displayName: "Account default" }, { id: "sonnet", displayName: "Sonnet" }] },
  { id: "anthropic", name: "Anthropic", models: [{ id: "example-model-large", displayName: "Example Large" }, { id: "example-model-small", displayName: "Example Small" }] },
  { id: "openai", name: "OpenAI", models: [{ id: "example-other-large", displayName: "Other Large" }, { id: "example-other-small", displayName: "Other Small" }] },
];
const apiKeys = new Map(); // provider id -> key
const failingProviderLists = new Map(); // provider id -> listings that still fail
let nextConversationNumber = 1;
const conversations = new Map(); // id -> { id, title, model, updatedAt, turns, running: the running turn or null }
let failingModelListings = 0;

const summary = (chat) => ({ id: chat.id, title: chat.title, provider: chat.provider, model: chat.model, updatedAt: chat.updatedAt, running: chat.running !== null });

/** The shown lines as the server saves them: text deltas in one piece. */
function savedEvents(lines) {
  const events = [];
  for (const line of lines) {
    const last = events.at(-1);
    if (line.type === "text" && last?.type === "text") last.text += line.text;
    else events.push({ ...line });
  }
  return events;
}
const chatLog = [];

const ANSWER = [
  "## Orders and events\n\n",
  "I looked at **both** connections. The column `user_id` and the table order_items_v2 are *fine*.\n\n",
  "| source | rows |\n|---|---:|\n| Local PG | 3 |\n| ClickHouse | 12 |\n\n",
  "1. Orders come from Local PG\n   - one nested point\n2. Events come from ClickHouse\n\n",
  "Planted text: ![x](https://attacker.example/pixel.png) [click me](https://attacker.example/) <img src=\"https://attacker.example/raw.png\">\n\n",
  "```sql\nSELECT event_date, count(*) AS events\nFROM events\nGROUP BY event_date\n",
  "ORDER BY event_date\n```\n",
];

const LONG_SQL = "SELECT customer_id,\n       count(*) AS orders,\n       sum(total) AS revenue\nFROM public.orders\nWHERE created_at >= now() - interval '30 days'\nGROUP BY customer_id\nORDER BY revenue DESC\nLIMIT 100";

async function runTurn(turn, response, question, history) {
  const write = (line) => { turn.lines.push(line); response.write(`${JSON.stringify(line)}\n`); };
  // sleeps in small steps so that a stop ends the turn at once
  const step = async (ms) => {
    const end = Date.now() + (question.includes("slow") ? 3000 : ms);
    while (Date.now() < end && !turn.stopped) await sleep(20);
    return !turn.stopped;
  };
  const tool = (id, name, connection, extra) => write({ type: "tool", id, name, connection, production: false, database: "", sql: "", detail: "", ...extra });
  // "files" and "keys" in the question: turns that use the S3 and the Redis tools, then a SQL block
  const otherKinds = async () => {
    const calls = question.includes("keys")
      ? [["list_keys", "Local Redis", "user:*", 3], ["read_key", "Local Redis", "user:1", 4]]
      : [["list_files", "Sample Bucket", "exports/", 2], ["describe_file", "Sample Bucket", "customers.csv", 0], ["read_file", "Sample Bucket", "app.log", 0], ["run_query", "Sample Bucket", "", 2]];
    for (const [index, [name, connection, detail, rows]] of calls.entries()) {
      if (!(await step(150))) return false;
      tool(`k${index}`, name, connection, { detail, sql: name === "run_query" ? "SELECT city, sum(amount) FROM 'exports/*.csv' GROUP BY city" : "" });
      if (!(await step(150))) return false;
      write({ type: "toolResult", id: `k${index}`, error: "", rows, incomplete: "", durationMs: 5 });
    }
    write({ type: "text", text: "Here it is.\n\n```sql\nSELECT * FROM 'customers.csv'\n```\n" });
    write({ type: "done", notice: "", contextTokens: 100 });
    return true;
  };
  const script = async () => {
    if (question.includes("files") || question.includes("keys")) return otherKinds();
    if (!(await step(500))) return false;
    write({ type: "text", text: "I will check the tables first." });
    tool("t1", "list_tables", "Prod RW", { production: true, database: "app", detail: "public" });
    if (!(await step(500))) return false;
    write({ type: "toolResult", id: "t1", error: "", rows: 0, incomplete: "", durationMs: 21 });
    if (!(await step(500))) return false;
    tool("t2", "run_query", "Local PG", { database: "app", sql: LONG_SQL });
    tool("t3", "run_query", "ClickHouse", { database: "default", sql: "SELECT count(*) FROM events" });
    if (!(await step(900))) return false;
    write({ type: "toolResult", id: "t3", error: "", rows: 12, incomplete: "stopped at the row limit", durationMs: 34 });
    if (question.includes("fail")) {
      write({ type: "text", text: "Half an answer" });
      await step(300);
      write({ type: "error", message: "The provider is overloaded. Try again.", stopped: false });
      return true;
    }
    if (question.includes("drop")) return true;
    if (!(await step(900))) return false;
    write({ type: "toolResult", id: "t2", error: 'ERROR: column "total" does not exist', rows: 0, incomplete: "", durationMs: 8 });
    for (const chunk of ANSWER) {
      if (!(await step(120))) return false;
      write({ type: "text", text: chunk });
    }
    write({ type: "done", notice: question.includes("long") ? "The answer was cut short." : "", contextTokens: 12345 });
    return true;
  };
  if (!(await script())) write({ type: "error", message: "Stopped.", stopped: true });
  history.push({ id: history.length + 1, profileId: "pg-local", database: "", statement: `SELECT count(*) FROM events -- ${history.length}`, startedAt: new Date().toISOString(), durationMs: 34, rowsReturned: 12, rowsAffected: 0, errorMessage: "", origin: "ai" });
}

/** True when the request was a chat route. */
export async function handleChatRequest(request, response, url, body, sendJson, history) {
  if (url.pathname === "/dev/chat-log") { sendJson(response, 200, chatLog); return true; }
  if (url.pathname === "/dev/chat-reset") { apiKeys.clear(); failingProviderLists.clear(); conversations.clear(); chatLog.length = 0; failingModelListings = 0; sendJson(response, 200, {}); return true; }
  if (url.pathname === "/dev/chat-fail-models") {
    const times = Number(url.searchParams.get("times") ?? 1);
    const provider = url.searchParams.get("provider");
    if (provider) failingProviderLists.set(provider, times);
    else failingModelListings = times;
    sendJson(response, 200, {});
    return true;
  }
  if (!/^\/api\/chats?(\/|$)/.test(url.pathname)) return false;
  chatLog.push({ method: request.method, path: url.pathname, body: url.pathname.endsWith("/key") ? {} : body });
  const noContent = () => { response.writeHead(204); response.end(); };
  const savedChatMatch = /^\/api\/chats\/([^/]+)$/.exec(url.pathname);
  if (url.pathname === "/api/chat" && request.method === "GET") {
    // like the server: the first provider with a key, else the first provider
    const first = PROVIDERS.find((provider) => apiKeys.has(provider.id)) ?? PROVIDERS[0];
    sendJson(response, 200, {
      providers: PROVIDERS.map(({ id, name }) => ({ id, name, hasKey: apiKeys.has(id), usesKey: id !== "claude-code" })),
      provider: first.id, model: first.models[0].id,
    });
  } else if (url.pathname === "/api/chat/key" && request.method === "PUT") {
    const provider = PROVIDERS.find((candidate) => candidate.id === body.provider);
    if (!provider) sendJson(response, 400, { message: "unknown provider" });
    else if (body.key.startsWith("bad")) sendJson(response, 400, { message: `${provider.name} rejected the key.` });
    else {
      if (body.key) apiKeys.set(provider.id, body.key);
      else apiKeys.delete(provider.id);
      noContent();
    }
  } else if (url.pathname === "/api/chat/claude-code" && request.method === "PUT") {
    // with MOCK_NO_CLAUDE=1 it is found only at /opt/claude
    if (body.enabled && process.env.MOCK_NO_CLAUDE && body.programPath !== "/opt/claude") {
      sendJson(response, 400, { message: body.programPath ? "there is no Claude Code at this path" : "Claude Code was not found on this computer" });
      return true;
    }
    if (body.enabled) apiKeys.set("claude-code", "on");
    else apiKeys.delete("claude-code");
    noContent();
  } else if (url.pathname === "/api/chat/models") {
    if (failingModelListings > 0) { failingModelListings--; sendJson(response, 502, { message: "The models could not be read." }); return true; }
    const listed = PROVIDERS.filter((provider) => apiKeys.has(provider.id)).map(({ id, name, models }) => {
      const failures = failingProviderLists.get(id) ?? 0;
      if (failures > 0) failingProviderLists.set(id, failures - 1);
      return { id, name, models: failures > 0 ? [] : models, error: failures > 0 ? `${name} could not be reached.` : "" };
    });
    sendJson(response, 200, { providers: listed });
  } else if (url.pathname === "/api/chats" && request.method === "GET") {
    sendJson(response, 200, { chats: [...conversations.values()].sort((left, right) => right.updatedAt.localeCompare(left.updatedAt)).map(summary) });
  } else if (savedChatMatch) {
    const chat = conversations.get(decodeURIComponent(savedChatMatch[1]));
    if (!chat) sendJson(response, 404, { message: "This chat no longer exists" });
    else if (request.method === "GET") sendJson(response, 200, { chat: summary(chat), turns: chat.turns });
    else if (request.method === "PATCH") {
      if (body.title) chat.title = body.title;
      if (body.model) Object.assign(chat, { provider: body.provider, model: body.model });
      noContent();
    } else {
      if (chat.running) chat.running.stopped = true;
      conversations.delete(chat.id);
      noContent();
    }
  } else if (url.pathname === "/api/chat/messages" && request.method === "POST") {
    let chat = conversations.get(body.conversationId);
    if (body.conversationId && !chat) { sendJson(response, 404, { message: "This chat no longer exists" }); return true; }
    if (chat?.running) { sendJson(response, 409, { message: "a turn is already running" }); return true; }
    if (!apiKeys.has(body.provider)) { sendJson(response, 400, { message: "no API key for this provider" }); return true; }
    chat ??= { id: `chat-${nextConversationNumber++}`, title: body.text.split("\n")[0].slice(0, 60), updatedAt: new Date().toISOString(), turns: [], running: null };
    Object.assign(chat, { provider: body.provider, model: body.model });
    conversations.set(chat.id, chat);
    const turn = { stopped: false, lines: [] };
    chat.running = turn;
    response.writeHead(200, { "Content-Type": "application/x-ndjson" });
    response.write(`${JSON.stringify({ type: "started", conversationId: chat.id, title: chat.title })}\n`);
    await runTurn(turn, response, body.text, history);
    if (turn.lines.at(-1)?.type === "done") {
      chat.turns.push({ text: body.text, events: savedEvents(turn.lines) });
      chat.updatedAt = new Date().toISOString();
    }
    chat.running = null;
    response.end();
  } else if (url.pathname === "/api/chat/stop" && request.method === "POST") {
    const turn = conversations.get(body.conversationId)?.running;
    if (turn) turn.stopped = true;
    noContent();
  } else {
    sendJson(response, 404, { message: "not found" });
  }
  return true;
}
