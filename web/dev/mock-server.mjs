// Manual-testing mock of the dbpad Go API. Not part of the app.
// Usage: node dev/mock-server.mjs [--seed] [--shared]   (PORT=7457 default), then open http://127.0.0.1:7457/
// Starts with ZERO profiles. --seed adds the old test profiles (Local PG, Prod PG, Prod RW, ClickHouse);
// The seed also has two Redis profiles: "Local Redis" and "Prod Redis" (prod, writable); data and rules are in mock-redis.mjs.
// --s3 adds one S3 profile, listed last, with invented files (mock-files.mjs).
// --ai turns AI access on for Local PG, ClickHouse, Prod RW, Local Redis and an S3 "Sample Bucket" (with --seed); the chat routes are in mock-chat.mjs.
// --shared adds one shared (team) profile "Team DB" for the 403/read-only tests.
// /api/profiles POST/PUT/DELETE/test are in-memory: duplicate names -> 400, test is ok only for host 127.0.0.1
// (host "127.0.0.2" answers ok with a ClickHouse version warning), PUT/POST bodies are echoed at GET /dev/last-profile-body.
// Batch runs: "slowN" anywhere in a statement delays it N ms (cancel and session close interrupt the delay), "err …" fails,
// INSERT/UPDATE/DELETE/CREATE/SET/… answer without a result set, a session runs one query at a time (409 otherwise), an
// error inside BEGIN leaves the transaction aborted until ROLLBACK/COMMIT. GET /dev/sessions reports the highest number of
// concurrent queries and the open/closed session ids (/dev/sessions-reset clears them).
// Serves ../dist too. Try SQL: "select 1", "big" (100k x 50), "grid" (5 rows, timestamps), "err", "reset", "ro", "ddl", "json".
// Sort/filter re-queries (SELECT * FROM (\n<sql>\n) AS dbpad_result [WHERE ..] [ORDER BY n DIR, ..]) are unwrapped and
// applied to "grid" data; filter "bad" returns a column error, "id > N" filters, "id = 999" yields one row (id 999).
// /api/edit/describe|preview|apply are faked: only the "grid" result is editable (table public.users, keyColumns ["id"]);
// apply answers 422 when a change's key id is 999, 409 "table changed" when a change sets name to "stale",
// 409 busy when it sets name to "busy", and inUserTransaction:true when it sets note to "intx".
// Column filters are plain WHERE text (no bound parameters): terms like `"col" = 'x'`, `"col" IN (1, 2)`,
// `("col" IN (…) OR "col" IS NULL)`, `"col" IS [NOT] NULL`, `"col"::text ILIKE '%x%'` (and `id > N` free text) are evaluated on
// "grid" by mock-where.mjs (also ClickHouse spellings: `col`, toString(col) LIKE …); the values query
// (SELECT "col" AS value, count(*) AS rows FROM (\n<sql>\n) AS dbpad_values GROUP BY 1 …) answers with counts over "grid" ("values-err" in the
// inner SQL answers an error; "values-slow" waits 600 ms).
// Table tabs: `SELECT * FROM "public"."users"|"orders"|"regions" [WHERE ..] [ORDER BY ..]` is answered from mock-tables.mjs
// (users = the grid data, orders/regions have foreign keys; GET /api/profiles/{id}/foreign-keys answers from the same file,
// GET /dev/foreign-key-requests lists the requests); the console statement "orders" runs the orders table.
// Saved consoles: in-memory /api/profiles/{id}/consoles + /api/consoles/{id} (mock-consoles.mjs, with /dev/consoles-* hooks).
// Profile "Prod RW" is prod and writable (describe answers editable); "Prod PG" is read-only.
import http from "node:http";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { MOCK_TABLES, TABLE_TAB_PATTERN, foreignKeyRequests, foreignKeysFor, tableOrderBy } from "./mock-tables.mjs";
import { handleDumpRequest, handleFileWrite } from "./mock-dump.mjs";
import { handleChatRequest } from "./mock-chat.mjs";
import { handleConsoleRequest } from "./mock-consoles.mjs";
import { handleFilesRequest, s3Profile } from "./mock-files.mjs";
import { handleRedisRequest } from "./mock-redis.mjs";
import { rowMatchesWhere } from "./mock-where.mjs";
import { estimateFor, explorerLog, handleExplorerRequest, indexLog, refreshCounts, resetExplorerState } from "./mock-explorer.mjs";

const PORT = Number(process.env.PORT ?? process.env.DBPAD_PORT ?? 7457);
const distDir = path.join(path.dirname(fileURLToPath(import.meta.url)), "../dist");
const seedProfiles = [
  { id: "pg-local", name: "Local PG", kind: "postgres", host: "localhost", port: 5432, database: "app", user: "me", tls: false, readOnly: false, prod: false, origin: "personal", hasPassword: true },
  { id: "pg-prod", name: "Prod PG", kind: "postgres", host: "db.prod", port: 5432, database: "app", user: "ro", tls: true, readOnly: true, prod: true, origin: "shared", hasPassword: false },
  { id: "pg-prod-rw", name: "Prod RW", kind: "postgres", host: "db.prod2", port: 5432, database: "app", user: "rw", tls: true, readOnly: false, prod: true, origin: "shared", hasPassword: true },
  { id: "ch-1", name: "ClickHouse", kind: "clickhouse", host: "ch", port: 8123, database: "default", user: "default", tls: false, protocol: "http", readOnly: false, prod: false, color: "#22c55e", origin: "shared", hasPassword: true },
  { id: "redis-local", name: "Local Redis", kind: "redis", host: "localhost", port: 6379, database: "0", user: "", tls: false, readOnly: false, prod: false, origin: "personal", hasPassword: false },
  // prod and writable on purpose: the typed-confirmation rules (428) only apply to writable profiles; the read-only 403 is tested with a read-only profile made in the form
  { id: "redis-prod", name: "Prod Redis", kind: "redis", host: "redis.prod", port: 6379, database: "0", user: "app", tls: true, readOnly: false, prod: true, origin: "personal", hasPassword: true },
];
const sharedProfile = { id: "pg-team", name: "Team DB", kind: "postgres", host: "team.db", port: 5432, database: "app", user: "team", tls: true, readOnly: true, prod: false, origin: "shared", hasPassword: false };
const profiles = [
  ...(process.argv.includes("--seed") ? seedProfiles : []),
  ...(process.argv.includes("--shared") ? [sharedProfile] : []),
  ...(process.argv.includes("--s3") ? [s3Profile] : []),
];
if (process.argv.includes("--ai")) {
  if (!profiles.includes(s3Profile)) profiles.push(s3Profile);
  for (const profile of profiles) {
    if (!["pg-local", "ch-1", "pg-prod-rw", "redis-local", "s3-local"].includes(profile.id)) continue;
    profile.aiAccess = true;
    if (profile.prod) profile.readOnlyUser = "reader";
  }
}
const savedPasswords = new Map();
const aiAccessLog = [];
let failNextReadOnlyPassword = false;
const supportsAiAccess = (kind) => ["postgres", "clickhouse", "redis", "s3"].includes(kind);
// like the server, a saved read-only password is only reported while there is a user it belongs to
const withAiFields = (profile) => ({ aiAccess: false, ...profile, hasReadOnlyPassword: Boolean(profile.readOnlyUser && profile.hasReadOnlyPassword) });
let clipboardText = "";
let lastProfileBody = null;
let nextProfileNumber = 1;
// --seed starts with one statement an AI tool ran, for the "AI" label in the history panel
const history = process.argv.includes("--seed")
  ? [{ id: 1, profileId: "pg-local", database: "", statement: "SELECT count(*) FROM users", startedAt: new Date().toISOString(), durationMs: 4, rowsReturned: 1, rowsAffected: 0, errorMessage: "", origin: "ai" }]
  : [];
const queryLog = [];
const sessionCloses = [];
// Session ids with an open transaction: BEGIN opens, COMMIT/ROLLBACK closes; reported as `inTransaction` on done/error.
const sessionsInTransaction = new Set();
const abortedSessions = new Set();
const openSessions = new Set();
const runningBySession = new Map();
let maxConcurrentQueries = 0;
const mimeTypes = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css" };

function splitStatements(sql) {
  const statements = [];
  let start = 0;
  for (let i = 0; i <= sql.length; i++) {
    if (i === sql.length || sql[i] === ";") {
      const text = sql.slice(start, i).trim();
      if (text) { const textStart = start + sql.slice(start).search(/\S/); statements.push({ text, start: textStart, end: textStart + text.length }); }
      start = i + 1;
    }
  }
  return statements;
}

const GRID_ROWS = [
  [3, "carol", "2026-12-19 10:11:12.123456+00", "plain"],
  [1, "alice", "2026-01-02 03:04:05.000001+00", null],
  [2, "bob", "2026-06-15 23:59:59.999999+00", "tab\there"],
  [5, "erin", "2026-03-03 00:00:00.500000+00", "multi\nline"],
  [4, "dave", "2026-11-30 12:00:00.000000+00", "x"],
];
const GRID_COLUMN_INDEX = { id: 0, name: 1, created_at: 2, note: 3 };

const readBody = (request) => new Promise((resolve) => {
  let raw = ""; request.on("data", (chunk) => (raw += chunk)); request.on("end", () => resolve(raw ? JSON.parse(raw) : {}));
});
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const sendJson = (response, status, body) => { response.writeHead(status, { "Content-Type": "application/json" }); response.end(JSON.stringify(body)); };

http.createServer(async (request, response) => {
  const url = new URL(request.url, `http://${request.headers.host}`);
  if (!url.pathname.startsWith("/api/") && !url.pathname.startsWith("/dev/")) {
    const filePath = path.join(distDir, url.pathname === "/" ? "index.html" : url.pathname);
    if (!fs.existsSync(filePath)) { response.writeHead(404); return response.end(); }
    response.writeHead(200, { "Content-Type": mimeTypes[path.extname(filePath)] ?? "application/octet-stream" });
    return fs.createReadStream(filePath).pipe(response);
  }
  if (url.pathname === "/api/files/write") return handleFileWrite(request, response, url, sendJson);
  const body = request.method === "GET" || request.method === "DELETE" ? {} : await readBody(request);
  if ((await handleDumpRequest(request, response, url, body, profiles, sendJson)) !== false) return;
  if (await handleRedisRequest(request, response, url, body, profiles, sendJson)) return;
  if (await handleConsoleRequest(request, response, url, body, profiles, sendJson)) return;
  if (await handleChatRequest(request, response, url, body, sendJson, history)) return;
  if (url.pathname === "/api/profiles" && request.method === "GET") return sendJson(response, 200, { profiles: profiles.map(withAiFields) });
  // AI access: both routes work for shared connections too; /dev/ai-access-log records what was sent, /dev/fail-read-only-password fails the next one
  if (url.pathname === "/api/ai-access" && request.method === "GET") return sendJson(response, 200, { command: "/Applications/dbpad.app/Contents/MacOS/dbpad-mcp", arguments: ["-shared-profiles", "/example/team.yaml"] });
  if (url.pathname === "/dev/ai-access-log") return sendJson(response, 200, aiAccessLog);
  if (url.pathname === "/dev/fail-read-only-password") { failNextReadOnlyPassword = true; return sendJson(response, 200, {}); }
  const aiSettingMatch = /^\/api\/profiles\/([^/]+)\/(read-only-password|ai-access)$/.exec(url.pathname);
  if (aiSettingMatch && request.method === "PUT") {
    const aiProfile = profiles.find((candidate) => candidate.id === decodeURIComponent(aiSettingMatch[1]));
    if (!aiProfile) return sendJson(response, 404, { message: "unknown profile" });
    aiAccessLog.push({ profileId: aiProfile.id, route: aiSettingMatch[2], body });
    if (aiSettingMatch[2] === "read-only-password") {
      if (failNextReadOnlyPassword) { failNextReadOnlyPassword = false; return sendJson(response, 500, { message: "could not save the password (mock)" }); }
      aiProfile.hasReadOnlyPassword = body.password !== "";
    } else {
      if (!supportsAiAccess(aiProfile.kind)) return sendJson(response, 400, { message: "this kind of connection has no AI access" });
      if (body.enabled && aiProfile.prod && !aiProfile.readOnlyUser) return sendJson(response, 400, { message: "a production connection needs a read-only user for AI access" });
      aiProfile.aiAccess = body.enabled;
    }
    response.writeHead(204);
    return response.end();
  }
  // a read-only user with "writer" in its name can write, one with "unreachable" fails the check
  const checkMatch = /^\/api\/profiles\/([^/]+)\/ai-access\/check$/.exec(url.pathname);
  if (checkMatch && request.method === "POST") {
    const readOnlyUser = profiles.find((candidate) => candidate.id === decodeURIComponent(checkMatch[1]))?.readOnlyUser ?? "";
    if (readOnlyUser.includes("unreachable")) return sendJson(response, 200, { checked: false, canChange: [], message: "connection refused (mock)" });
    return sendJson(response, 200, { checked: readOnlyUser !== "", canChange: readOnlyUser.includes("writer") ? ["the data of public.orders, public.users and 12 more", "create tables in public"] : [] });
  }
  if (["/api/profiles", "/api/profiles/test"].includes(url.pathname) || /^\/api\/profiles\/[^/]+$/.test(url.pathname)) {
    if (["POST", "PUT"].includes(request.method) && body.readOnlyUser !== undefined && !supportsAiAccess(body.kind)) {
      return sendJson(response, 400, { message: "this kind of connection has no read-only user" });
    }
  }
  if (url.pathname === "/dev/explorer-log") return sendJson(response, 200, explorerLog);
  if (url.pathname === "/dev/refresh-counts") return sendJson(response, 200, refreshCounts);
  if (url.pathname === "/dev/index-log") return sendJson(response, 200, indexLog);
  if (url.pathname === "/dev/queries") return sendJson(response, 200, queryLog);
  if (url.pathname === "/dev/session-closes") return sendJson(response, 200, sessionCloses);
  if (url.pathname === "/dev/sessions") return sendJson(response, 200, { maxConcurrentQueries, running: runningBySession.size, open: [...openSessions], closed: sessionCloses.map((close) => close.sessionId) });
  if (url.pathname === "/dev/sessions-reset") { maxConcurrentQueries = 0; queryLog.length = 0; sessionCloses.length = 0; return sendJson(response, 200, {}); }
  if (url.pathname === "/dev/explorer-reset") { resetExplorerState(); queryLog.length = 0; sessionCloses.length = 0; return sendJson(response, 200, {}); }
  const foreignKeysMatch = /^\/api\/profiles\/([^/]+)\/foreign-keys$/.exec(url.pathname);
  if (foreignKeysMatch) {
    const foreignKeyProfile = profiles.find((candidate) => candidate.id === decodeURIComponent(foreignKeysMatch[1]));
    if (!foreignKeyProfile) return sendJson(response, 404, { message: "unknown profile" });
    if (foreignKeyProfile.kind !== "postgres") return sendJson(response, 422, { message: "foreign keys are only available for Postgres connections" });
    const tableOid = Number(url.searchParams.get("tableOid"));
    foreignKeyRequests.push({ profileId: foreignKeyProfile.id, database: url.searchParams.get("database") ?? "", tableOid });
    return sendJson(response, 200, foreignKeysFor(tableOid));
  }
  if (url.pathname === "/dev/foreign-key-requests") return sendJson(response, 200, foreignKeyRequests);
  if (await handleFilesRequest(request, response, url, profiles, sendJson)) return;
  if (await handleExplorerRequest(request, response, url, body, profiles, sendJson)) return;
  if (/^\/api\/profiles\/[^/]+\/estimate$/.test(url.pathname)) return sendJson(response, 200, estimateFor(body.sql));
  if (url.pathname === "/api/profiles/test" && request.method === "POST") {
    if (body.asReadOnlyUser) {
      if (body.password === "wrong") return sendJson(response, 200, { ok: false, message: "password authentication failed (mock)" });
      return sendJson(response, 200, { ok: true, serverVersion: "", latencyMs: 9, ...(body.kind === "s3" ? {} : { readOnlyCheck: { checked: true, canChange: body.readOnlyUser.includes("writer") ? ["the data of public.orders (database shop)"] : [] } }) });
    }
    if (body.host === "127.0.0.1") return sendJson(response, 200, { ok: true, serverVersion: body.kind === "clickhouse" ? "24.3.1" : body.kind === "redis" ? "7.2.4" : "16.2", latencyMs: 12, ...(body.kind === "clickhouse" ? { warning: "ClickHouse 24.3.1: dbpad targets 25.8" } : {}) });
    return sendJson(response, 200, { ok: false, message: "connection refused" });
  }
  if (url.pathname === "/api/profiles" && request.method === "POST") {
    lastProfileBody = body;
    if (!body.name || !body.host) return sendJson(response, 400, { message: "name and host are required" });
    if (profiles.some((profile) => profile.name === body.name)) return sendJson(response, 400, { message: `a connection named "${body.name}" already exists` });
    const { password, ...profileFields } = body;
    const createdProfile = { readOnly: false, ...profileFields, id: `p-${nextProfileNumber++}`, origin: "personal", hasPassword: Boolean(password) };
    profiles.push(createdProfile);
    return sendJson(response, 201, withAiFields(createdProfile));
  }
  const profileMatch = /^\/api\/profiles\/([^/]+)$/.exec(url.pathname);
  if (profileMatch && ["PUT", "DELETE"].includes(request.method)) {
    const existingProfile = profiles.find((profile) => profile.id === decodeURIComponent(profileMatch[1]));
    if (!existingProfile) return sendJson(response, 404, { message: "unknown profile" });
    if (existingProfile.origin === "shared") return sendJson(response, 403, { message: "shared connections are managed in the team file" });
    if (request.method === "DELETE") { profiles.splice(profiles.indexOf(existingProfile), 1); response.writeHead(204); return response.end(); }
    lastProfileBody = body;
    if (profiles.some((profile) => profile.id !== existingProfile.id && profile.name === body.name)) return sendJson(response, 400, { message: `a connection named "${body.name}" already exists` });
    const { password, ...profileFields } = body;
    delete existingProfile.readOnlyUser;
    Object.assign(existingProfile, profileFields);
    if (password === "") existingProfile.hasPassword = false;
    else if (password !== undefined) existingProfile.hasPassword = true;
    return sendJson(response, 200, withAiFields(existingProfile));
  }
  if (url.pathname === "/dev/last-profile-body") return sendJson(response, 200, lastProfileBody);
  if (url.pathname.endsWith("/password") && request.method === "GET") return sendJson(response, 200, { password: savedPasswords.get(url.pathname.split("/")[3]) ?? "mock-p@ss" });
  if (url.pathname === "/api/clipboard") { clipboardText = body.text; response.writeHead(204); return response.end(); }
  if (url.pathname === "/dev/clipboard") return sendJson(response, 200, { text: clipboardText });
  if (url.pathname.endsWith("/password")) { const passwordProfile = profiles.find((candidate) => url.pathname.includes(candidate.id)); passwordProfile.hasPassword = true; savedPasswords.set(passwordProfile.id, body.password); response.writeHead(204); return response.end(); }
  if (url.pathname === "/api/statements") {
    const statements = splitStatements(body.sql);
    const current = statements.find((s) => (body.offset ?? 0) >= s.start && (body.offset ?? 0) <= s.end) ?? statements.at(-1);
    return sendJson(response, 200, { statements, current });
  }
  if (url.pathname === "/api/history") return sendJson(response, 200, { entries: history.filter((e) => e.statement.includes(url.searchParams.get("q") ?? "")).reverse() });
  if (url.pathname.startsWith("/api/edit/")) {
    const profile = profiles.find((candidate) => candidate.id === body.profileId);
    const gridColumns = ["id", "name", "created_at", "note"];
    const isGridResult = Array.isArray(body.columns) && body.columns.length === 4 && body.columns.every((column, index) => column.name === gridColumns[index]);
    if (url.pathname === "/api/edit/describe") openSessions.add(body.sessionId);
    const editTarget = { editable: true, schema: "public", table: "users", tableOid: 16384, keyColumns: ["id"], columnNames: { 0: "id", 1: "name", 2: "created_at", 3: "note" } };
    if (url.pathname === "/api/edit/describe") {
      if (profile?.kind !== "postgres") return sendJson(response, 200, { editable: false, reason: "editing is supported for Postgres only" });
      if (profile.readOnly) return sendJson(response, 200, { editable: false, reason: "read-only profile" });
      return sendJson(response, 200, isGridResult ? editTarget : { editable: false, reason: "no primary key in result" });
    }
    if (profile?.readOnly) return sendJson(response, 403, { message: "read-only profile: editing is disabled" });
    const changes = body.changes ?? [];
    if (url.pathname === "/api/edit/preview") {
      return sendJson(response, 200, { statements: changes.map((change) => `${change.kind.toUpperCase()} public.users -- ${JSON.stringify(change.key ?? {})} ${JSON.stringify(change.values ?? {})}`) });
    }
    if (url.pathname === "/api/edit/apply") {
      if (changes.some((change) => change.values?.name === "stale")) return sendJson(response, 409, { message: "table changed, re-run the query" });
      if (changes.some((change) => change.values?.name === "busy")) return sendJson(response, 409, { message: "a statement is already running in this tab" });
      const badIndex = changes.findIndex((change) => change.key?.id === 999);
      if (badIndex >= 0) return sendJson(response, 422, { message: `change ${badIndex + 1} (${changes[badIndex].kind} id=999): expected 1 row, affected 0` });
      await sleep(30);
      return sendJson(response, 200, { applied: changes.length, inUserTransaction: changes.some((change) => change.values?.note === "intx") });
    }
  }
  if (url.pathname === "/api/session/close") {
    sessionCloses.push(body); sessionsInTransaction.delete(body.sessionId); abortedSessions.delete(body.sessionId); openSessions.delete(body.sessionId);
    runningBySession.get(body.sessionId)?.interrupt?.("connection closed");
  }
  if (url.pathname === "/api/query/cancel") {
    for (const running of runningBySession.values()) if (running.queryId === body.queryId) running.interrupt?.("query cancelled");
  }
  if (url.pathname === "/api/query/cancel" || url.pathname === "/api/session/close") { response.writeHead(204); return response.end(); }
  if (url.pathname === "/api/query") {
    queryLog.push({ sessionId: body.sessionId, profileId: body.profileId, database: body.database ?? "", sql: body.sql, params: body.params ?? {} });
    if (runningBySession.has(body.sessionId)) return sendJson(response, 409, { message: "a statement is already running in this tab" });
    const running = { queryId: body.queryId, interrupt: null };
    runningBySession.set(body.sessionId, running);
    openSessions.add(body.sessionId);
    maxConcurrentQueries = Math.max(maxConcurrentQueries, runningBySession.size);
    // freed just before the response ends, so the client's next query never counts as concurrent with this one
    const endResponse = response.end.bind(response);
    response.end = (...endArguments) => {
      if (runningBySession.get(body.sessionId) === running) runningBySession.delete(body.sessionId);
      return endResponse(...endArguments);
    };
    /** Waits; resolves with the reason when a cancel or a session close interrupted it, else null. */
    const pause = (milliseconds) => new Promise((resolve) => {
      const timer = setTimeout(() => resolve(null), milliseconds);
      running.interrupt = (reason) => { clearTimeout(timer); resolve(reason); };
    });
    const interrupted = (reason) => {
      write({ type: "error", message: `ERROR: ${reason}`, cancelled: reason === "query cancelled", sessionReset: false, readOnlyBlocked: false });
      return response.end();
    };
    response.writeHead(200, { "Content-Type": "application/x-ndjson" });
    const write = (event) => {
      if (event.type === "error" && event.sessionReset) { sessionsInTransaction.delete(body.sessionId); abortedSessions.delete(body.sessionId); openSessions.delete(body.sessionId); }
      else if (event.type === "error" && sessionsInTransaction.has(body.sessionId)) abortedSessions.add(body.sessionId);
      const inTransaction = sessionsInTransaction.has(body.sessionId);
      if (event.type === "done") event = { ...event, summary: { ...event.summary, inTransaction } };
      if (event.type === "error") event = { ...event, inTransaction };
      response.write(JSON.stringify(event) + "\n");
    };
    const whereDialect = profiles.find((profile) => profile.id === body.profileId)?.kind === "clickhouse" ? "clickhouse" : "postgres";
    let statementCase = body.sql.trim(); // WHERE text keeps its case (literals are compared as typed); `sql` is lower-cased for matching
    let sql = statementCase.toLowerCase();
    if (/^begin\b/.test(sql)) sessionsInTransaction.add(body.sessionId);
    else if (/^(commit|rollback|end)\b/.test(sql)) { sessionsInTransaction.delete(body.sessionId); abortedSessions.delete(body.sessionId); }
    if (abortedSessions.has(body.sessionId)) {
      write({ type: "error", message: "ERROR: current transaction is aborted, commands ignored until end of transaction block", cancelled: false, sessionReset: false, readOnlyBlocked: false });
      return response.end();
    }
    if (/^(begin|commit|rollback|end)\b/.test(sql)) sql = "ddl";
    let wrapperOrderBy = [];
    let wrapperFilter = "";
    const wrapped = /^select \* from \(\n([\s\S]*)\n\) as dbpad_result(?:\nwhere ([^\n]*))?(?:\norder by ([^\n]*))?$/i.exec(statementCase);
    if (wrapped) {
      statementCase = wrapped[1].trim();
      sql = statementCase.toLowerCase();
      wrapperFilter = wrapped[2] ?? "";
      wrapperOrderBy = (wrapped[3] ?? "").split(",").filter(Boolean).map((item) => { const [position, direction] = item.trim().split(" "); return { column: Number(position) - 1, descending: direction.toLowerCase() === "desc" }; });
      if (wrapperFilter.toLowerCase() === "bad") {
        write({ type: "error", message: 'ERROR: column "bad" does not exist', cancelled: false, sessionReset: false, readOnlyBlocked: false });
        return response.end();
      }
    }
    const valuesQuery = /^select ["`](\w+)["`] as value, count\(\*\) as rows from \(\n([\s\S]*)\n\) as dbpad_values group by 1 order by 2 desc limit 100$/i.exec(body.sql.trim());
    // the filter (other columns' terms + the typed search) sits in an inner wrapped query
    const filteredValuesSource = valuesQuery ? /^select \* from \(\n([\s\S]*)\n\) as dbpad_result\nwhere ([^\n]*)$/i.exec(valuesQuery[2]) : null;
    const valuesSource = filteredValuesSource?.[1] ?? valuesQuery?.[2] ?? "";
    const valuesFilter = filteredValuesSource?.[2] ?? "";
    if (valuesQuery) {
      if (valuesSource.includes("values-err")) {
        write({ type: "error", message: 'ERROR: could not load values', cancelled: false, sessionReset: false, readOnlyBlocked: false });
        return response.end();
      }
      if (valuesSource.includes("values-slow")) await sleep(600);
      // values over a mock table (`select * from "public"."regions"`) use that table's rows, everything else the grid data
      const valuesTable = TABLE_TAB_PATTERN.exec(valuesSource.trim());
      const valuesMockTable = valuesTable ? MOCK_TABLES[`${valuesTable[1]}.${valuesTable[2]}`.toLowerCase()] : undefined;
      const valuesRows = valuesMockTable ? (valuesMockTable.rows ?? GRID_ROWS) : GRID_ROWS;
      const columnIndex = valuesMockTable ? valuesMockTable.columns.findIndex(([name]) => name === valuesQuery[1]) : GRID_COLUMN_INDEX[valuesQuery[1]];
      const valuesColumnIndexMap = valuesMockTable
        ? Object.fromEntries(valuesMockTable.columns.map(([name], index) => [name, index])) : GRID_COLUMN_INDEX;
      const filteredValueRows = valuesFilter
        ? valuesRows.filter((row) => rowMatchesWhere(valuesFilter, row, valuesColumnIndexMap, whereDialect)) : valuesRows;
      const countsByValue = new Map();
      for (const row of filteredValueRows) countsByValue.set(row[columnIndex], (countsByValue.get(row[columnIndex]) ?? 0) + 1);
      const valueRows = [...countsByValue.entries()].sort((left, right) => right[1] - left[1]).slice(0, 100);
      write({ type: "columns", columns: [{ name: "value", type: "text" }, { name: "rows", type: "int8" }] });
      write({ type: "rows", rows: valueRows.map(([value, count]) => [value, count]) });
      write({ type: "done", summary: { hasResultSet: true, rowsReturned: valueRows.length, rowsAffected: 0, truncated: false, durationMs: 2 } });
      return response.end();
    }
    const started = Date.now();
    const record = (extra) => history.push({ id: history.length + 1, profileId: body.profileId, database: "", statement: body.sql, startedAt: new Date().toISOString(), durationMs: Date.now() - started, rowsReturned: 0, rowsAffected: 0, errorMessage: "", ...extra });
    const delay = /\bslow(\d+)\b/.exec(sql);
    if (delay) {
      const reason = await pause(Number(delay[1]));
      if (reason) return interrupted(reason);
      if (sql.startsWith("slow")) sql = "ddl";
    }
    if (/^err\b/.test(sql)) sql = "err";
    if (sql === "err" || sql === "reset" || sql === "ro") {
      await sleep(delay ? 0 : 200);
      write({ type: "error", message: sql === "err" ? 'ERROR: relation "nope" does not exist' : "boom", cancelled: false, sessionReset: sql === "reset", readOnlyBlocked: sql === "ro" });
      record({ errorMessage: "error" });
      return response.end();
    }
    if (sql === "slow") { const reason = await pause(3000); if (reason) return interrupted(reason); sql = "ddl"; }
    if (/^(insert|update|delete|create|drop|alter|truncate|set)\b/.test(sql)) {
      write({ type: "done", summary: { hasResultSet: false, rowsAffected: 1, rowsReturned: 0, truncated: false, durationMs: 1 } });
      record({ rowsAffected: 1 });
      return response.end();
    }
    if (sql === "ddl") { write({ type: "done", summary: { hasResultSet: false, rowsAffected: 0, rowsReturned: 0, truncated: false, durationMs: 5 } }); record({}); return response.end(); }
    if (sql === "orders") { sql = 'select * from "public"."orders"'; statementCase = sql; } // console query over a table with foreign keys
    const tableTab = TABLE_TAB_PATTERN.exec(statementCase);
    const mockTable = tableTab ? MOCK_TABLES[`${tableTab[1]}.${tableTab[2]}`.toLowerCase()] : undefined;
    if (tableTab && mockTable) {
      const columnNames = mockTable.columns.map(([name]) => name);
      const columnIndexMap = Object.fromEntries(columnNames.map((name, index) => [name, index]));
      const tableRows = mockTable.rows ?? GRID_ROWS;
      const whereText = tableTab[3] ?? "";
      let resultRows = whereText.toLowerCase() === "bad" ? [] : whereText
        ? tableRows.filter((row) => rowMatchesWhere(whereText, row, columnIndexMap, whereDialect)) : tableRows;
      if (whereText.toLowerCase() === "bad") {
        write({ type: "error", message: 'ERROR: column "bad" does not exist', cancelled: false, sessionReset: false, readOnlyBlocked: false });
        return response.end();
      }
      const orderKeys = tableOrderBy(tableTab[4], columnNames);
      resultRows = [...resultRows].sort((left, right) => {
        for (const { column, descending } of orderKeys) {
          const comparison = left[column] === right[column] ? 0 : (left[column] ?? "") < (right[column] ?? "") ? -1 : 1;
          if (comparison !== 0) return descending ? -comparison : comparison;
        }
        return 0;
      });
      write({ type: "columns", columns: mockTable.columns.map(([name, type], index) => ({ name, type, sourceTableOid: mockTable.oid, sourceColumnNumber: index + 1 })) });
      write({ type: "rows", rows: resultRows });
      write({ type: "done", summary: { hasResultSet: true, rowsReturned: resultRows.length, rowsAffected: 0, truncated: false, durationMs: 4 } });
      record({ rowsReturned: resultRows.length });
      return response.end();
    }
    if (sql === "grid" || sql === "select * from grid") {
      const gridRows = GRID_ROWS;
      let resultRows = wrapperFilter.toLowerCase() === "id = 999" ? [[999, "ghost", "2026-01-01 00:00:00+00", null]]
        : wrapperFilter ? gridRows.filter((row) => rowMatchesWhere(wrapperFilter, row, GRID_COLUMN_INDEX, whereDialect)) : gridRows;
      resultRows = [...resultRows].sort((left, right) => {
        for (const { column, descending } of wrapperOrderBy) {
          const comparison = left[column] === right[column] ? 0 : (left[column] ?? "") < (right[column] ?? "") ? -1 : 1;
          if (comparison !== 0) return descending ? -comparison : comparison;
        }
        return 0;
      });
      write({ type: "columns", columns: [{ name: "id", type: "int8", sourceTableOid: 16384, sourceColumnNumber: 1 }, { name: "name", type: "text", sourceTableOid: 16384, sourceColumnNumber: 2 }, { name: "created_at", type: "timestamptz", sourceTableOid: 16384, sourceColumnNumber: 3 }, { name: "note", type: "text", sourceTableOid: 16384, sourceColumnNumber: 4 }] });
      write({ type: "rows", rows: resultRows });
      write({ type: "done", summary: { hasResultSet: true, rowsReturned: resultRows.length, rowsAffected: 0, truncated: false, durationMs: 3 } });
      record({ rowsReturned: resultRows.length });
      return response.end();
    }
    const big = sql === "big" || /^select \* from big$/i.test(sql.trim());
    const columnCount = big ? 50 : 4;
    const total = big ? 100000 : 3;
    const cap = body.rowCap ?? 1000;
    write({ type: "columns", columns: Array.from({ length: columnCount }, (_, i) => ({ name: i === 0 ? "id" : `col_${i}`, type: i === 0 ? "int8" : i % 3 === 0 ? "jsonb" : "text" })) });
    const rowsToSend = Math.min(total, cap);
    for (let from = 0; from < rowsToSend; from += 500) {
      const rows = [];
      for (let r = from; r < Math.min(rowsToSend, from + 500); r++) {
        rows.push(Array.from({ length: columnCount }, (_, c) => c === 0 ? r + 1 : c % 3 === 0 ? { a: r, nested: [1, 2, { c }] } : c % 7 === 0 ? null : `row ${r} col ${c} ${sql === "json" ? '{"x":1}' : ""}`));
      }
      write({ type: "rows", rows });
      if (big) await sleep(2);
    }
    write({ type: "done", summary: { hasResultSet: true, rowsReturned: rowsToSend, rowsAffected: 0, truncated: total > cap, durationMs: Date.now() - started } });
    record({ rowsReturned: rowsToSend });
    return response.end();
  }
  sendJson(response, 404, { message: "not found" });
}).listen(PORT, "127.0.0.1", () => console.log(`mock on http://127.0.0.1:${PORT}/`));
