// Mock of the dump restore/export, tools, settings, native dialog, jobs and file-write endpoints (see docs/api.md).
// Dev endpoints: POST /dev/dump-config {pgDumpMajor, psqlMajor, tools:false}, POST /dev/dialog-set {openPath, savePath},
// GET /dev/dialog-log, GET /dev/dump-requests, GET /dev/file-writes, POST /dev/dump-reset.
// Behaviours: restore into a read-only profile -> 403, prod without confirmDatabase -> 428; a file path containing "fail" ends
// with exit code 3 and one error; "slow" runs 100 steps instead of 20 (150 ms each); export with pg_dump older than the server
// (17) -> 422 with the real message. Files ending in .dump inspect as custom archives, paths without extension as directories,
// "missing" is a 400.
const SERVER_MAJOR = 17;
const state = {};
function resetState() {
  state.config = { pgDumpMajor: 17, psqlMajor: 17, tools: true };
  state.dialog = { openPath: "/Users/test/app_dump.sql", savePath: "/Users/test/out.sql" };
  state.dialogLog = [];
  state.requests = [];
  state.fileWrites = [];
  state.settings = { postgresBinDir: "" };
  state.jobs = new Map();
  state.nextJob = 1;
}
resetState();

const tool = (name, major) => ({ path: `/opt/homebrew/opt/libpq/bin/${name}`, version: `${major}.5`, major: String(major) });

function startJob(kind, total, options = {}) {
  const job = {
    id: `job-${state.nextJob++}`, kind, step: 0, total, cancelled: false, done: null, lines: [], logSent: 0, errors: 0,
    bytesTotal: options.bytesTotal ?? 0, fail: options.fail ?? false, singleTransaction: options.singleTransaction ?? false,
  };
  state.jobs.set(job.id, job);
  job.lines.push(`$ ${kind === "restore" ? "psql --no-psqlrc --quiet -v ON_ERROR_STOP=1" : kind === "export" ? "pg_dump -Fp --strict-names" : "SELECT …"}`);
  job.timer = setInterval(() => {
    if (job.cancelled) {
      job.lines.push("psql: error: canceling statement due to user request");
      job.errors += 1;
      job.done = { exitCode: -1, durationMs: job.step * 150, errors: job.errors, cancelled: true, rolledBack: job.singleTransaction, message: "Cancelled." };
      return clearInterval(job.timer);
    }
    job.step += 1;
    job.lines.push(kind === "export-data" ? `rows ${job.step * 500}` : `COPY table_${job.step}`);
    if (job.fail && job.step === Math.floor(total / 2)) {
      job.lines.push('ERROR:  unrecognized configuration parameter "transaction_timeout"');
      job.errors += 1;
      job.done = { exitCode: 3, durationMs: job.step * 150, errors: job.errors, cancelled: false, rolledBack: job.singleTransaction, message: "psql exited with code 3." };
      return clearInterval(job.timer);
    }
    if (job.step >= total) {
      job.done = { exitCode: 0, durationMs: total * 150, errors: job.errors, cancelled: false, rolledBack: false, message: "" };
      clearInterval(job.timer);
    }
  }, 150);
  return job;
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

export async function handleFileWrite(request, response, url, sendJson) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  const text = Buffer.concat(chunks).toString("utf8");
  state.fileWrites.push({ path: url.searchParams.get("path"), bytes: Buffer.byteLength(text), text: text.slice(0, 200000) });
  return sendJson(response, 200, { path: url.searchParams.get("path"), bytes: Buffer.byteLength(text) });
}

export async function handleDumpRequest(request, response, url, body, profiles, sendJson) {
  const { pathname } = url;
  if (pathname === "/dev/dump-config") { Object.assign(state.config, body); return sendJson(response, 200, state.config); }
  if (pathname === "/dev/dialog-set") { Object.assign(state.dialog, body); return sendJson(response, 200, state.dialog); }
  if (pathname === "/dev/dialog-log") return sendJson(response, 200, state.dialogLog);
  if (pathname === "/dev/dump-requests") return sendJson(response, 200, state.requests);
  if (pathname === "/dev/file-writes") return sendJson(response, 200, state.fileWrites);
  if (pathname === "/dev/dump-reset") { for (const job of state.jobs.values()) clearInterval(job.timer); resetState(); return sendJson(response, 200, {}); }

  if (pathname === "/api/tools") {
    if (!state.config.tools) return sendJson(response, 200, { binDir: state.settings.postgresBinDir || undefined });
    return sendJson(response, 200, {
      psql: tool("psql", state.config.psqlMajor), pgRestore: tool("pg_restore", state.config.psqlMajor), pgDump: tool("pg_dump", state.config.pgDumpMajor),
      binDir: state.settings.postgresBinDir || undefined,
      candidates: [
        { directory: "/opt/homebrew/opt/libpq/bin", psql: "17.5", pgRestore: "17.5", pgDump: "17.5" },
        { directory: "/opt/homebrew/opt/postgresql@16/bin", psql: "16.9", pgRestore: "16.9", pgDump: "16.9" },
      ],
    });
  }
  if (pathname === "/api/settings") {
    if (request.method === "PUT") state.settings.postgresBinDir = body.postgresBinDir ?? "";
    return sendJson(response, 200, state.settings);
  }
  if (pathname === "/api/dialog/open" || pathname === "/api/dialog/save") {
    state.dialogLog.push({ kind: pathname.endsWith("open") ? "open" : "save", ...body });
    const chosen = pathname.endsWith("open") ? state.dialog.openPath : state.dialog.savePath;
    return sendJson(response, 200, { path: chosen || null });
  }
  if (pathname === "/api/dump/inspect") {
    const filePath = String(body.path ?? "");
    if (filePath.includes("missing")) return sendJson(response, 400, { message: `stat ${filePath}: no such file or directory` });
    const isDirectory = !/\.[a-z]+$/i.test(filePath);
    const format = isDirectory ? "directory" : filePath.endsWith(".dump") ? "custom" : "plain";
    return sendJson(response, 200, { format, sizeBytes: 186208700, directory: isDirectory });
  }
  if (pathname === "/api/jobs/restore") {
    state.requests.push({ endpoint: "restore", ...body });
    const profile = profiles.find((candidate) => candidate.id === body.profileId);
    if (!profile) return sendJson(response, 404, { message: "unknown profile" });
    if (profile.readOnly) return sendJson(response, 403, { message: "This connection is read-only. Turn read-only off in the connection settings to restore a dump." });
    const database = body.database || profile.database;
    if (profile.prod && body.confirmDatabase !== database) {
      return sendJson(response, 428, { message: `This is a prod connection: type the database name "${database}" to confirm the restore.`, confirmationRequired: true });
    }
    const slow = String(body.filePath).includes("slow");
    const job = startJob("restore", slow ? 100 : 20, { bytesTotal: 186208700, fail: String(body.filePath).includes("fail"), singleTransaction: body.singleTransaction });
    return sendJson(response, 202, { jobId: job.id, warnings: body.singleTransaction && !body.stopOnError ? ["A single transaction cannot continue after an error, so stop-on-error was turned on."] : [] });
  }
  if (pathname === "/api/jobs/export") {
    state.requests.push({ endpoint: "export", ...body });
    if (state.config.pgDumpMajor < SERVER_MAJOR) {
      return sendJson(response, 422, { message: `pg_dump ${state.config.pgDumpMajor} can't dump a Postgres ${SERVER_MAJOR} server. Install Postgres ${SERVER_MAJOR} client tools (e.g. \`brew install postgresql@${SERVER_MAJOR}\`) or set the binaries folder in Settings.` });
    }
    const job = startJob("export", 20);
    return sendJson(response, 202, { jobId: job.id });
  }
  if (pathname === "/api/jobs/export-data") {
    state.requests.push({ endpoint: "export-data", ...body });
    if (/^\s*(insert|update|delete)/i.test(body.sql)) return sendJson(response, 422, { message: "All rows re-runs the statement, so it is only offered for read statements." });
    const job = startJob("export-data", 20);
    return sendJson(response, 202, { jobId: job.id });
  }
  const eventsMatch = /^\/api\/jobs\/([^/]+)\/events$/.exec(pathname);
  if (eventsMatch) {
    const job = state.jobs.get(eventsMatch[1]);
    if (!job) return sendJson(response, 404, { message: "unknown job" });
    response.writeHead(200, { "Content-Type": "application/x-ndjson" });
    let closed = false;
    request.on("close", () => { closed = true; });
    let lastStep = -1;
    while (!closed) {
      if (job.step !== lastStep || lastStep === -1) {
        const bytesDone = job.bytesTotal ? Math.floor((job.step / job.total) * job.bytesTotal) : job.kind === "export" ? job.step * 1048576 : 0;
        response.write(`${JSON.stringify({ type: "progress", bytesDone, bytesTotal: job.bytesTotal, rowsDone: job.kind === "export-data" ? job.step * 500 : 0 })}\n`);
        lastStep = job.step;
      }
      if (job.logSent < job.lines.length || job.logSent === 0) {
        response.write(`${JSON.stringify({ type: "log", lines: job.lines.slice(job.logSent), errorLines: job.errors })}\n`);
        job.logSent = job.lines.length;
      }
      if (job.done) { response.write(`${JSON.stringify({ type: "done", ...job.done })}\n`); return response.end(); }
      await sleep(100);
    }
    return undefined;
  }
  const cancelMatch = /^\/api\/jobs\/([^/]+)\/cancel$/.exec(pathname);
  if (cancelMatch) {
    const job = state.jobs.get(cancelMatch[1]);
    if (!job) return sendJson(response, 404, { message: "unknown job" });
    job.cancelled = true;
    response.writeHead(204);
    return response.end();
  }
  return false;
}
