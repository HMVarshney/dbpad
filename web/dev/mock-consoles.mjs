// In-memory mock of the console endpoints (see docs/api.md "Saved consoles"); mirrors internal/consoles semantics.
// Dev hooks: GET /dev/consoles-state, GET /dev/consoles-log, POST /dev/consoles-reset,
// POST /dev/consoles-fail {count, delayMs?} (the next `count` saves answer 500), POST /dev/consoles-external {id, text} (an outside edit).
const consoles = []; // { id, profileId, name, database, text, modifiedAt (Date), lastOpenedAt (Date) }
const log = { creates: [], puts: [], patches: [], deletes: [], opens: [] };
let nextId = 1;
let clock = Date.now();
let failNextSaves = 0;
let saveDelayMs = 0;
const trash = [];

const tick = () => { clock += 5; return new Date(clock); };
const info = (item) => ({
  id: item.id, name: item.name, database: item.database, sizeBytes: Buffer.byteLength(item.text),
  modifiedAt: item.modifiedAt.toISOString(), lastOpenedAt: item.lastOpenedAt.toISOString(),
});

function nameProblem(rawName) {
  const name = rawName.trim().replace(/\.sql$/, "");
  if (name === "") return "name must not be empty";
  if ([...name].length > 100) return "name must be at most 100 characters";
  if (name.startsWith(".")) return "name must not start with a dot";
  if (/[/\\]/.test(name)) return "name must not contain / or \\";
  if (name.includes("..")) return "name must not contain ..";
  if (/[\u0000-\u001f]/.test(name)) return "name must not contain control characters";
  return "";
}

export async function handleConsoleRequest(request, response, url, body, profiles, sendJson) {
  const path = url.pathname;
  if (path === "/dev/consoles-state") return sendJson(response, 200, consoles.map((item) => ({ ...info(item), profileId: item.profileId, text: item.text }))), true;
  if (path === "/dev/consoles-log") return sendJson(response, 200, { ...log, trash }), true;
  if (path === "/dev/consoles-reset") {
    consoles.length = 0; trash.length = 0; failNextSaves = 0; saveDelayMs = 0;
    for (const key of Object.keys(log)) log[key].length = 0;
    return sendJson(response, 200, {}), true;
  }
  if (path === "/dev/consoles-fail") { failNextSaves = body.count ?? 1; saveDelayMs = body.delayMs ?? 0; return sendJson(response, 200, {}), true; }
  if (path === "/dev/consoles-external") {
    const item = consoles.find((candidate) => candidate.id === body.id);
    if (!item) return sendJson(response, 404, { message: "console not found" }), true;
    item.text = body.text; item.modifiedAt = tick();
    return sendJson(response, 200, info(item)), true;
  }

  const listMatch = /^\/api\/profiles\/([^/]+)\/consoles$/.exec(path);
  if (listMatch) {
    const profileId = decodeURIComponent(listMatch[1]);
    if (!profiles.some((profile) => profile.id === profileId)) return sendJson(response, 404, { message: `unknown profile: ${profileId}` }), true;
    if (request.method === "GET") {
      const mine = consoles.filter((item) => item.profileId === profileId).sort((first, second) => second.modifiedAt - first.modifiedAt);
      return sendJson(response, 200, mine.map(info)), true;
    }
    if (request.method === "POST") {
      let suffix = 0;
      const taken = new Set(consoles.filter((item) => item.profileId === profileId).map((item) => item.name.toLowerCase()));
      while (taken.has((suffix === 0 ? "console" : `console_${suffix}`))) suffix++;
      const now = tick();
      const item = { id: `c${nextId++}`, profileId, name: suffix === 0 ? "console" : `console_${suffix}`, database: body.database ?? "", text: "", modifiedAt: now, lastOpenedAt: now };
      consoles.push(item);
      log.creates.push({ profileId, id: item.id, name: item.name, database: item.database });
      return sendJson(response, 201, { ...info(item), text: "" }), true;
    }
  }

  const itemMatch = /^\/api\/consoles\/([^/]+)$/.exec(path);
  if (itemMatch) {
    const item = consoles.find((candidate) => candidate.id === decodeURIComponent(itemMatch[1]));
    if (!item) return sendJson(response, 404, { message: "console not found" }), true;
    if (request.method === "GET") {
      item.lastOpenedAt = tick();
      log.opens.push(item.id);
      return sendJson(response, 200, { ...info(item), text: item.text }), true;
    }
    if (request.method === "PUT") {
      log.puts.push({ id: item.id, text: body.text, baseModifiedAt: body.baseModifiedAt ?? null, at: Date.now() });
      if (saveDelayMs) await new Promise((resolve) => setTimeout(resolve, saveDelayMs));
      if (failNextSaves > 0) { failNextSaves--; return sendJson(response, 500, { message: "console storage: disk is full" }), true; }
      if (body.baseModifiedAt && new Date(body.baseModifiedAt).getTime() !== item.modifiedAt.getTime() && item.text !== body.text) {
        return sendJson(response, 409, { message: "the console file was changed outside dbpad", code: "modified_on_disk", text: item.text, modifiedAt: item.modifiedAt.toISOString() }), true;
      }
      item.text = body.text; item.modifiedAt = tick();
      return sendJson(response, 200, info(item)), true;
    }
    if (request.method === "PATCH") {
      log.patches.push({ id: item.id, ...body });
      if (body.name !== undefined) {
        const problem = nameProblem(body.name);
        if (problem) return sendJson(response, 400, { message: problem }), true;
        const newName = body.name.trim().replace(/\.sql$/, "");
        if (consoles.some((other) => other.id !== item.id && other.profileId === item.profileId && other.name.toLowerCase() === newName.toLowerCase())) {
          return sendJson(response, 400, { message: "a console with this name already exists" }), true;
        }
        item.name = newName;
      }
      if (body.database !== undefined) item.database = body.database;
      return sendJson(response, 200, info(item)), true;
    }
    if (request.method === "DELETE") {
      log.deletes.push({ id: item.id, name: item.name, text: item.text });
      trash.push({ ...info(item), text: item.text });
      consoles.splice(consoles.indexOf(item), 1);
      response.writeHead(204); response.end();
      return true;
    }
  }
  return false;
}
