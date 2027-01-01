import type { AiAccessProgram, ReadOnlyCheck } from "./state/aiAccess";
import type {
  ActivityEntry, ConnectionTestResult, ConsoleConflict, ConsoleDocument, ConsoleInfo, DatabasesResult, EditRequest, ForeignKeys, EditResult, EditTarget, HistoryEntry, Kind, ObjectDefinition,
  ObjectDescription, ObjectKind, ObjectRef, ObjectsResult, Profile, ProfileSubmission, ReadEstimate, RunRequest, SchemasResult, SearchResult,
  Statement, StreamEvent, TestSubmission, DialogFilter, DumpInspection, ExportDataRequest, ExportDumpRequest, JobEvent, JobStartResult,
  ChatMessageRequest, ChatModelChoice, ChatProviderModels, ChatStatus, ChatStreamEvent, ChatSummary, SavedChatTurn,
  RestoreRequest, ToolsResult, RedisCommandResult, RedisDatabasesResult, RedisEditRequest, RedisKeyDetail, RedisKeyPage,
  RedisValuePage, FileContent, FileDescription, FilePage,
} from "./types";
import { indexScopeParams, type IndexScope } from "./components/explorer/databaseSelection";

export class ApiError extends Error {
  constructor(message: string, readonly status: number, readonly body?: unknown) {
    super(message);
  }
}

const JSON_HEADERS = { "Content-Type": "application/json" };

async function errorFromResponse(httpResponse: Response): Promise<ApiError> {
  let message = `HTTP ${httpResponse.status}`;
  let errorBody: unknown;
  try {
    errorBody = await httpResponse.json();
    if (errorBody && typeof errorBody === "object" && "message" in errorBody) {
      message = String((errorBody as { message: unknown }).message);
    }
  } catch {
    /* body was not JSON */
  }
  return new ApiError(message, httpResponse.status, errorBody);
}

async function requestJson<ResponseBody>(method: string, path: string, body?: unknown): Promise<ResponseBody> {
  const httpResponse = await fetch(path, {
    method,
    headers: JSON_HEADERS,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!httpResponse.ok) throw await errorFromResponse(httpResponse);
  if (httpResponse.status === 204) return undefined as ResponseBody;
  return (await httpResponse.json()) as ResponseBody;
}

export async function fetchProfiles(): Promise<Profile[]> {
  const profilesResponse = await requestJson<{ profiles: Profile[] }>("GET", "api/profiles");
  return profilesResponse.profiles;
}

export async function fetchProfilePassword(profileId: string): Promise<string> {
  return (await getJson<{ password: string }>(`api/profiles/${encodeURIComponent(profileId)}/password`)).password;
}

export function setClipboard(text: string): Promise<void> {
  return requestJson("POST", "api/clipboard", { text });
}

export function setProfilePassword(profileId: string, password: string): Promise<void> {
  return requestJson("PUT", `api/profiles/${encodeURIComponent(profileId)}/password`, { password });
}

export function setReadOnlyPassword(profileId: string, password: string): Promise<void> {
  return requestJson("PUT", `api/profiles/${encodeURIComponent(profileId)}/read-only-password`, { password });
}

export function setAiAccess(profileId: string, enabled: boolean): Promise<void> {
  return requestJson("PUT", `api/profiles/${encodeURIComponent(profileId)}/ai-access`, { enabled });
}

/** Asks the server what the saved read-only user may change; `checked` is false where that cannot be asked. */
export function checkReadOnlyUser(profileId: string): Promise<ReadOnlyCheck> {
  return requestJson("POST", `api/profiles/${encodeURIComponent(profileId)}/ai-access/check`, {});
}

export function fetchAiAccessProgram(): Promise<AiAccessProgram> {
  return requestJson("GET", "api/ai-access");
}

export function createProfile(profileSubmission: ProfileSubmission): Promise<Profile> {
  return requestJson("POST", "api/profiles", profileSubmission);
}

export function updateProfile(profileId: string, profileSubmission: ProfileSubmission): Promise<Profile> {
  return requestJson("PUT", `api/profiles/${encodeURIComponent(profileId)}`, profileSubmission);
}

export function deleteProfile(profileId: string): Promise<void> {
  return requestJson("DELETE", `api/profiles/${encodeURIComponent(profileId)}`);
}

export function testProfile(testSubmission: TestSubmission): Promise<ConnectionTestResult> {
  return requestJson("POST", "api/profiles/test", testSubmission);
}

export function fetchStatements(
  sql: string, kind: Kind, offset?: number,
): Promise<{ statements: Statement[]; current?: Statement }> {
  return requestJson("POST", "api/statements", { sql, kind, offset });
}

/** Colours the native title bar to match the page, and checks the chosen mode in the native View > Theme menu. */
export function setWindowTheme(theme: "light" | "dark", mode: "system" | "light" | "dark"): Promise<void> {
  return requestJson("PUT", "api/window/theme", { theme, mode });
}

export function cancelQuery(queryId: string): Promise<void> {
  return requestJson("POST", "api/query/cancel", { queryId });
}

export function closeSession(sessionId: string): Promise<void> {
  return requestJson("POST", "api/session/close", { sessionId });
}

export function describeEditTarget(editRequest: EditRequest): Promise<EditTarget> {
  return requestJson("POST", "api/edit/describe", editRequest);
}

export async function previewEdit(editRequest: EditRequest): Promise<string[]> {
  const previewResponse = await requestJson<{ statements: string[] }>("POST", "api/edit/preview", editRequest);
  return previewResponse.statements;
}

export function applyEdit(editRequest: EditRequest): Promise<EditResult> {
  return requestJson("POST", "api/edit/apply", editRequest);
}

export async function fetchHistory(profileId: string, searchText: string, limit = 200): Promise<HistoryEntry[]> {
  const queryParams = new URLSearchParams({ profileId, q: searchText, limit: String(limit) });
  const historyResponse = await requestJson<{ entries: HistoryEntry[] }>("GET", `api/history?${queryParams}`);
  return historyResponse.entries;
}

function parseStreamEvent(line: string): StreamEvent | null {
  const parsedLine: unknown = JSON.parse(line);
  if (!parsedLine || typeof parsedLine !== "object" || !("type" in parsedLine)) return null;
  const eventType = (parsedLine as { type: unknown }).type;
  if (eventType === "columns" || eventType === "rows" || eventType === "done" || eventType === "error") {
    return parsedLine as StreamEvent;
  }
  return null;
}

/** Set where the web view cannot stream (Windows): the response is one round, this names the stream to continue. */
const ROUND_HEADER = "X-Dbpad-Continue";

/** Calls `onLine` for each line of a streamed response as it arrives. Throws ApiError for non-2xx responses. */
async function streamLines(path: string, requestOptions: RequestInit, onLine: (line: string) => void): Promise<void> {
  const textDecoder = new TextDecoder();
  let pendingText = "";
  const takeLines = (text: string) => {
    const lines = (pendingText + text).split("\n");
    pendingText = lines.pop() ?? "";
    for (const line of lines) if (line.trim()) onLine(line);
  };
  let httpResponse = await fetch(path, requestOptions);
  for (;;) {
    if (!httpResponse.ok) throw await errorFromResponse(httpResponse);
    const nextStream = httpResponse.headers.get(ROUND_HEADER);
    const streamReader = httpResponse.body?.getReader();
    if (!streamReader && !nextStream) throw new ApiError("Response has no body", httpResponse.status);
    while (streamReader) {
      const { done, value } = await streamReader.read();
      if (done) break;
      takeLines(textDecoder.decode(value, { stream: true }));
    }
    if (!nextStream) break;
    httpResponse = await fetch(`api/streams/${encodeURIComponent(nextStream)}`, { signal: requestOptions.signal });
  }
  takeLines(`${textDecoder.decode()}\n`);
}

/**
 * POSTs a run request and invokes `onEvent` for each NDJSON line as it arrives.
 * Throws ApiError for non-2xx responses (e.g. 409 when the tab already has a running statement).
 */
export async function streamQuery(runRequest: RunRequest, onEvent: (streamEvent: StreamEvent) => void): Promise<void> {
  await streamLines("api/query", { method: "POST", headers: JSON_HEADERS, body: JSON.stringify(runRequest) }, (line) => {
    const streamEvent = parseStreamEvent(line);
    if (streamEvent) onEvent(streamEvent);
  });
}

// ---------- AI chat ----------

const CHAT_EVENT_TYPES: readonly string[] = ["started", "text", "tool", "toolResult", "done", "error"];

function parseChatEvent(line: string): ChatStreamEvent | null {
  const parsedLine: unknown = JSON.parse(line);
  if (!parsedLine || typeof parsedLine !== "object" || !("type" in parsedLine)) return null;
  return CHAT_EVENT_TYPES.includes(String((parsedLine as { type: unknown }).type)) ? parsedLine as ChatStreamEvent : null;
}

export function fetchChatStatus(): Promise<ChatStatus> {
  return getJson("api/chat");
}

/** "" deletes the key. ApiError 400 when the provider rejects it or cannot be reached. */
export function saveChatKey(provider: string, key: string): Promise<void> {
  return requestJson("PUT", "api/chat/key", { provider, key });
}

/** ApiError 400 says why the Claude Code installed on this computer cannot be used. */
/** programPath: where the program is, "" = dbpad looks for it, omitted = as saved. */
export function saveUseClaudeCode(enabled: boolean, programPath?: string): Promise<void> {
  return requestJson("PUT", "api/chat/claude-code", { enabled, programPath });
}

/** Throws ApiError for non-2xx: 404 the chat is gone, 409 a turn is already running. */
export async function streamChatMessage(
  messageRequest: ChatMessageRequest, onEvent: (chatEvent: ChatStreamEvent) => void,
): Promise<void> {
  const requestOptions = { method: "POST", headers: JSON_HEADERS, body: JSON.stringify(messageRequest) };
  await streamLines("api/chat/messages", requestOptions, (line) => {
    const chatEvent = parseChatEvent(line);
    if (chatEvent) onEvent(chatEvent);
  });
}

/** Aborting the fetch does not reach the Go side; only this stops a turn. */
export function stopChat(conversationId: string): Promise<void> {
  return requestJson("POST", "api/chat/stop", { conversationId });
}

/** The models of every provider that has a key. */
export async function fetchChatModels(): Promise<ChatProviderModels[]> {
  return (await getJson<{ providers: ChatProviderModels[] }>("api/chat/models")).providers;
}

/** The saved chats, the last used first. */
export async function fetchChats(): Promise<ChatSummary[]> {
  return (await getJson<{ chats: ChatSummary[] }>("api/chats")).chats;
}

export function fetchChat(chatId: string): Promise<{ chat: ChatSummary; turns: SavedChatTurn[] }> {
  return getJson(`api/chats/${encodeURIComponent(chatId)}`);
}

export function updateChat(chatId: string, changes: { title?: string } | ChatModelChoice): Promise<void> {
  return requestJson("PATCH", `api/chats/${encodeURIComponent(chatId)}`, changes);
}

/** Also stops the chat if it is answering. */
export function deleteChat(chatId: string): Promise<void> {
  return requestJson("DELETE", `api/chats/${encodeURIComponent(chatId)}`);
}

// ---------- object explorer ----------

function explorerPath(profileId: string, endpoint: string, queryParams?: Record<string, string | undefined>): string {
  const searchParams = new URLSearchParams();
  for (const [parameterName, parameterValue] of Object.entries(queryParams ?? {})) {
    if (parameterValue !== undefined) searchParams.set(parameterName, parameterValue);
  }
  const queryText = searchParams.toString();
  return `api/profiles/${encodeURIComponent(profileId)}/${endpoint}${queryText ? `?${queryText}` : ""}`;
}

async function getJson<ResponseBody>(path: string, abortSignal?: AbortSignal): Promise<ResponseBody> {
  const httpResponse = await fetch(path, { signal: abortSignal });
  if (!httpResponse.ok) throw await errorFromResponse(httpResponse);
  return (await httpResponse.json()) as ResponseBody;
}

/** Largest listing the server returns (docs/api.md); the explorer virtualizes it. */
export const OBJECTS_LIMIT = 20000;
/** The server's maximum: "Load all" in the tree. */
export const ALL_OBJECTS_LIMIT = 200000;

export function fetchDatabases(profileId: string): Promise<DatabasesResult> {
  return getJson(explorerPath(profileId, "databases"));
}

/** Rows a ClickHouse query would read, per table; nothing is run. */
export async function estimateRead(profileId: string, database: string, sql: string): Promise<ReadEstimate[]> {
  return (await requestJson<{ tables: ReadEstimate[] }>("POST", `api/profiles/${encodeURIComponent(profileId)}/estimate`, { database, sql })).tables;
}

export function fetchSchemas(profileId: string, database: string): Promise<SchemasResult> {
  return getJson(explorerPath(profileId, "schemas", { database: database || undefined }));
}

export function fetchObjects(profileId: string, database: string, schema: string, limit = OBJECTS_LIMIT): Promise<ObjectsResult> {
  return getJson(explorerPath(profileId, "objects", {
    database: database || undefined, schema: schema || undefined, limit: String(limit),
  }));
}

export interface SearchOptions {
  kinds?: readonly ObjectKind[];
  limit?: number;
  /** ClickHouse: search the saved names only, never read missing ones from the server. */
  savedOnly?: boolean;
}

/**
 * `GET search`. `database` is the Postgres database; `scope` (ClickHouse) names the databases the server may index
 * and search: the selected ones only.
 */
export function searchPath(
  profileId: string, query: string, database: string | undefined, scope: IndexScope | undefined, options: SearchOptions = {},
): string {
  return explorerPath(profileId, "search", {
    q: query, database: database || undefined, limit: String(options.limit ?? 200), ...(scope ? indexScopeParams(scope) : {}),
    kinds: options.kinds?.join(","), savedOnly: options.savedOnly ? "1" : undefined,
  });
}

export function searchObjects(
  profileId: string, query: string, database: string | undefined, scope: IndexScope | undefined, abortSignal: AbortSignal,
  options?: SearchOptions,
): Promise<SearchResult> {
  return getJson(searchPath(profileId, query, database, scope, options), abortSignal);
}

function objectRefParams(objectRef: ObjectRef): Record<string, string | undefined> {
  return {
    database: objectRef.database || undefined,
    schema: objectRef.schema || undefined,
    name: objectRef.name,
    kind: objectRef.kind,
    arguments: objectRef.arguments,
  };
}

export function describeObject(profileId: string, objectRef: ObjectRef): Promise<ObjectDescription> {
  return getJson(explorerPath(profileId, "object", objectRefParams(objectRef)));
}

export function fetchDefinition(profileId: string, objectRef: ObjectRef): Promise<ObjectDefinition> {
  return getJson(explorerPath(profileId, "definition", objectRefParams(objectRef)));
}

/** Explicit user action only: re-reads one database's (or schema's) listing from the server. */
export function refreshListing(profileId: string, database: string, schema?: string): Promise<{ cachedAt: string }> {
  return requestJson("POST", explorerPath(profileId, "refresh", {
    database: database || undefined, schema: schema || undefined,
  }));
}

/** Explicit user action only: rebuilds the connection's name index and discards its cached listings. */
export function refreshIndex(profileId: string, scope: IndexScope | undefined): Promise<{ started: boolean }> {
  return requestJson("POST", indexRefreshPath(profileId, scope));
}

/** `POST index/refresh`: only the selected databases are rebuilt (ClickHouse; Postgres ignores the scope). */
export function indexRefreshPath(profileId: string, scope: IndexScope | undefined): string {
  return explorerPath(profileId, "index/refresh", scope ? indexScopeParams(scope) : undefined);
}

/** Postgres only: both directions of a table's foreign keys (server-cached until the explorer refreshes). */
export function fetchForeignKeys(profileId: string, database: string, tableOid: number): Promise<ForeignKeys> {
  return getJson(explorerPath(profileId, "foreign-keys", { database: database || undefined, tableOid: String(tableOid) }));
}

/** The other sessions' running statements on the server, longest first (always live). */
export async function fetchActivity(profileId: string): Promise<ActivityEntry[]> {
  const activityResponse = await getJson<{ entries: ActivityEntry[] }>(explorerPath(profileId, "activity"));
  return activityResponse.entries;
}

/** Stops one statement (pg_cancel_backend / KILL QUERY); the session itself stays open. */
export function cancelActivity(profileId: string, entryId: string): Promise<void> {
  return requestJson("POST", explorerPath(profileId, "activity/cancel"), { id: entryId });
}

// ---------- tools, dialogs, dump jobs ----------

export function fetchTools(): Promise<ToolsResult> {
  return getJson("api/tools");
}

export function fetchSettings(): Promise<{ postgresBinDir: string }> {
  return getJson("api/settings");
}

export function saveSettings(postgresBinDir: string): Promise<{ postgresBinDir: string }> {
  return requestJson("PUT", "api/settings", { postgresBinDir });
}

/** Native open dialog; null when the user cancelled. */
export async function openFileDialog(options: { title: string; filters?: DialogFilter[]; directory?: boolean }): Promise<string | null> {
  const answer = await requestJson<{ path: string | null }>("POST", "api/dialog/open", options);
  return answer.path;
}

/** Native save dialog; null when the user cancelled. */
export async function saveFileDialog(options: { title: string; defaultName: string; filters?: DialogFilter[] }): Promise<string | null> {
  const answer = await requestJson<{ path: string | null }>("POST", "api/dialog/save", options);
  return answer.path;
}

export function inspectDump(path: string): Promise<DumpInspection> {
  return requestJson("POST", "api/dump/inspect", { path });
}

export function startRestore(restoreRequest: RestoreRequest): Promise<JobStartResult> {
  return requestJson("POST", "api/jobs/restore", restoreRequest);
}

export function startDumpExport(exportRequest: ExportDumpRequest): Promise<JobStartResult> {
  return requestJson("POST", "api/jobs/export", exportRequest);
}

export function startDataExport(exportRequest: ExportDataRequest): Promise<JobStartResult> {
  return requestJson("POST", "api/jobs/export-data", exportRequest);
}

export function cancelJob(jobId: string): Promise<void> {
  return requestJson("POST", `api/jobs/${encodeURIComponent(jobId)}/cancel`);
}

/** Writes already serialized text (the grid's loaded rows) to a path chosen in the save dialog; the Go side streams it to disk. */
export function writeFile(path: string, chunks: readonly string[]): Promise<{ path: string; bytes: number }> {
  return fetch(`api/files/write?path=${encodeURIComponent(path)}`, { method: "POST", body: new Blob([...chunks]) })
    .then(async (httpResponse) => {
      if (!httpResponse.ok) throw await errorFromResponse(httpResponse);
      return (await httpResponse.json()) as { path: string; bytes: number };
    });
}

/** Streams a job's NDJSON events (a snapshot first, then updates) until the job is done or the signal aborts. */
export function streamJobEvents(jobId: string, onEvent: (jobEvent: JobEvent) => void, abortSignal?: AbortSignal): Promise<void> {
  return streamLines(`api/jobs/${encodeURIComponent(jobId)}/events`, { signal: abortSignal }, (line) => {
    const parsedLine = JSON.parse(line) as JobEvent;
    if (parsedLine.type === "progress" || parsedLine.type === "log" || parsedLine.type === "done") onEvent(parsedLine);
  });
}

// ---------- saved consoles ----------

export function listConsoles(profileId: string): Promise<ConsoleInfo[]> {
  return requestJson("GET", `api/profiles/${encodeURIComponent(profileId)}/consoles`);
}

export function createConsole(profileId: string, database: string): Promise<ConsoleDocument> {
  return requestJson("POST", `api/profiles/${encodeURIComponent(profileId)}/consoles`, { database });
}

export function fetchConsole(consoleId: string): Promise<ConsoleDocument> {
  return requestJson("GET", `api/consoles/${encodeURIComponent(consoleId)}`);
}

/** Saves the text; `baseModifiedAt` makes the server refuse (ApiError 409, `conflictOf`) when the file changed on disk. */
export function saveConsoleText(consoleId: string, text: string, baseModifiedAt?: string): Promise<ConsoleInfo> {
  return requestJson("PUT", `api/consoles/${encodeURIComponent(consoleId)}`, { text, baseModifiedAt });
}

export function updateConsole(consoleId: string, changes: { name?: string; database?: string }): Promise<ConsoleInfo> {
  return requestJson("PATCH", `api/consoles/${encodeURIComponent(consoleId)}`, changes);
}

export function deleteConsole(consoleId: string): Promise<void> {
  return requestJson("DELETE", `api/consoles/${encodeURIComponent(consoleId)}`);
}

/** The disk text of a 409 from `saveConsoleText`, or undefined for any other error. */
export function conflictOf(requestError: unknown): ConsoleConflict | undefined {
  if (!(requestError instanceof ApiError) || requestError.status !== 409) return undefined;
  const body = requestError.body as { code?: unknown; text?: unknown; modifiedAt?: unknown } | undefined;
  if (body?.code !== "modified_on_disk" || typeof body.text !== "string" || typeof body.modifiedAt !== "string") return undefined;
  return { text: body.text, modifiedAt: body.modifiedAt };
}

// ---------- Redis ----------

/** Keys per page of the explorer tree and the search (the server scans until it has this many, at most 5,000). */
export const REDIS_KEYS_PAGE_SIZE = 1000;

export function fetchRedisDatabases(profileId: string): Promise<RedisDatabasesResult> {
  return getJson(explorerPath(profileId, "redis/databases"));
}

export function fetchRedisKeys(
  profileId: string, databaseIndex: string, match: string, cursor: string, abortSignal?: AbortSignal,
): Promise<RedisKeyPage> {
  return getJson(explorerPath(profileId, "redis/keys", {
    db: databaseIndex, match: match === "" ? undefined : match, cursor, count: String(REDIS_KEYS_PAGE_SIZE),
  }), abortSignal);
}

export function fetchRedisKeyDetail(profileId: string, databaseIndex: string, key: string): Promise<RedisKeyDetail> {
  return getJson(explorerPath(profileId, "redis/key", { db: databaseIndex, key }));
}

export function fetchRedisValue(
  profileId: string, request: { db: string; key: string; cursor?: string; count?: number; match?: string },
): Promise<RedisValuePage> {
  return requestJson("POST", explorerPath(profileId, "redis/value"), request);
}

/** The exact commands the edits would run (display only). */
export async function previewRedisEdit(profileId: string, request: RedisEditRequest): Promise<string[]> {
  const previewResponse = await requestJson<{ commands: string[] }>("POST", explorerPath(profileId, "redis/edit/preview"), request);
  return previewResponse.commands;
}

/** Runs the edits in one MULTI/EXEC. ApiError 403 = read-only, 409 = the key changed type, 428 = prod: resend with `confirmKey`. */
export async function applyRedisEdit(profileId: string, request: RedisEditRequest): Promise<string[]> {
  const applyResponse = await requestJson<{ commands: string[] }>("POST", explorerPath(profileId, "redis/edit/apply"), request);
  return applyResponse.commands;
}

/** One console command line. ApiError 428 = dangerous command: resend with `confirm` = the connection name. */
export function runRedisCommand(profileId: string, databaseIndex: string, command: string, confirm?: string): Promise<RedisCommandResult> {
  return requestJson("POST", explorerPath(profileId, "redis/command"), { db: databaseIndex, command, confirm });
}

// ---------- S3 files ----------

function filesPath(profileId: string, action: string, path: string, token = ""): string {
  const query = new URLSearchParams({ path });
  if (token) query.set("token", token);
  return `api/profiles/${encodeURIComponent(profileId)}/files${action}?${query.toString()}`;
}

/** One page of a folder (`path` "" = the connection's folder). */
export function fetchFiles(profileId: string, path: string, token = ""): Promise<FilePage> {
  return requestJson("GET", filesPath(profileId, "", path, token));
}

export function describeFiles(profileId: string, path: string): Promise<FileDescription> {
  return requestJson("GET", filesPath(profileId, "/describe", path));
}

/** A text or image file's content, for the preview. */
export function fetchFileContent(profileId: string, path: string): Promise<FileContent> {
  return requestJson("GET", filesPath(profileId, "/content", path));
}

/** Forgets the cached listings and file indexes of a connection. */
export function refreshFiles(profileId: string): Promise<void> {
  return requestJson("POST", `api/profiles/${encodeURIComponent(profileId)}/files/refresh`);
}
