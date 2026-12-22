// In-memory mock of the Redis endpoints (docs/api.md "Redis"). Each Redis profile gets its own copy of the seeded data
// (db0: ~3,000 keys, db2: 50 keys). Rules mirror the Go side: never-allowed commands 400, then the read-only allowlist 403,
// then dangerous commands 428 (typed connection name in `confirm`), edits 403 read-only / 428 prod (typed key in `confirmKey`) / 409 type.
// Dev hooks: GET /dev/redis-log (every edit/apply and command request), POST /dev/redis-reset (drops the stores and the log).
const MIB = 1024 * 1024;
const NEVER_ALLOWED = new Set(["SELECT", "MULTI", "EXEC", "DISCARD", "WATCH", "UNWATCH", "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE", "MONITOR", "SYNC", "PSYNC", "QUIT", "RESET", "CLIENT", "HELLO", "AUTH"]);
const DANGEROUS = new Set(["FLUSHALL", "FLUSHDB", "KEYS", "SHUTDOWN", "DEBUG", "CONFIG", "SWAPDB", "MIGRATE", "REPLICAOF", "SLAVEOF", "FAILOVER", "SCRIPT FLUSH", "FUNCTION FLUSH", "FUNCTION DELETE", "ACL"]);
const READ_ALLOWLIST = new Set(("GET GETRANGE MGET STRLEN EXISTS TYPE TTL PTTL EXPIRETIME PEXPIRETIME DBSIZE INFO PING ECHO TIME LASTSAVE SCAN HSCAN SSCAN ZSCAN HGET HMGET HGETALL HKEYS HVALS HLEN "
  + "HEXISTS HSTRLEN HRANDFIELD LRANGE LINDEX LLEN LPOS SMEMBERS SISMEMBER SMISMEMBER SCARD SRANDMEMBER SINTER SUNION SDIFF SINTERCARD ZRANGE ZREVRANGE ZRANGEBYSCORE ZREVRANGEBYSCORE ZRANGEBYLEX ZREVRANGEBYLEX ZSCORE ZMSCORE ZRANK "
  + "ZREVRANK ZCARD ZCOUNT ZLEXCOUNT ZRANDMEMBER XRANGE XREVRANGE XLEN XINFO XPENDING GEOPOS GEODIST GEOSEARCH GEOHASH PFCOUNT BITCOUNT BITPOS GETBIT RANDOMKEY COMMAND JSON.GET JSON.MGET JSON.TYPE JSON.STRLEN JSON.ARRLEN JSON.OBJKEYS JSON.OBJLEN").split(" "));
const READ_SUBCOMMANDS = { OBJECT: null, MEMORY: new Set(["USAGE", "STATS"]), SLOWLOG: new Set(["GET", "LEN"]), LATENCY: new Set(["LATEST", "HISTORY"]), CONFIG: new Set(["GET"]), ACL: new Set(["WHOAMI", "CAT"]) };

const stores = new Map(); // profileId -> { dbs: Map<number, { keys: Map<string, entry>, order: string[] }> }
const log = [];

function pseudoRandom(seed) {
  let state = seed;
  return () => { state = (state * 1664525 + 1013904223) % 4294967296; return state / 4294967296; };
}

function newDatabase() { return { keys: new Map(), order: [] }; }

function putKey(database, key, type, value, ttlMs = -1) {
  if (!database.keys.has(key)) database.order.push(key);
  database.keys.set(key, { type, value, expiresAt: ttlMs >= 0 ? Date.now() + ttlMs : null });
}

function seedStore() {
  const random = pseudoRandom(42);
  const db0 = newDatabase();
  const db2 = newDatabase();
  for (let number = 1; number <= 1500; number++) {
    const sessionId = (number * 2654435761 % 4294967296).toString(16).padStart(8, "0");
    putKey(db0, `session:${sessionId}`, "string", JSON.stringify({ userId: number % 800 + 1, createdAt: 1766000000 + number }), (5 + number % 55) * 60_000);
  }
  const plans = ["free", "pro", "team"];
  for (let number = 1; number <= 800; number++) {
    putKey(db0, `user:${number}:profile`, "hash", [
      ["name", `User ${number}`], ["email", `user${number}@example.com`], ["plan", plans[number % 3]],
      ["prefs", JSON.stringify({ theme: number % 2 ? "dark" : "light", notifications: { email: true, push: number % 3 === 0 }, langs: ["en", "hi"] })],
    ]);
  }
  for (let number = 1; number <= 650; number++) {
    putKey(db0, `tags:${number}`, "set", ["red", "green", "blue", "x" + number, "y" + number % 7].slice(0, 2 + number % 4));
  }
  putKey(db0, "queue:jobs", "list", Array.from({ length: 250 }, (_unused, index) => JSON.stringify({ id: index + 1, task: index % 2 ? "email" : "resize", attempts: 0 })));
  putKey(db0, "leaderboard", "zset", Array.from({ length: 120 }, (_unused, index) => [`player${index + 1}`, Math.round(random() * 10000) / 10]).sort((first, second) => first[1] - second[1]));
  putKey(db0, "events", "stream", Array.from({ length: 60 }, (_unused, index) => ({ id: `${1766000000000 + index * 1000}-0`, fields: [["type", index % 3 ? "login" : "logout"], ["user", String(index % 20 + 1)]] })));
  putKey(db0, "config:app", "string", JSON.stringify({ name: "dbpad-demo", features: { beta: true, limits: { rps: 100, burst: 250 } }, regions: ["ap-south-1", "eu-west-1"] }));
  putKey(db0, "greeting", "string", "hello from redis");
  putKey(db0, "counter", "string", "42");
  putKey(db0, "big:blob", "string", "x".repeat(MIB + 200_000));
  for (let number = 1; number <= 50; number++) putKey(db2, `cache:${number}`, "string", `cached value ${number}`, number % 5 === 0 ? -1 : 90_000 + number * 1000);
  // SCAN order is not sorted: shuffle once
  for (const database of [db0, db2]) {
    for (let index = database.order.length - 1; index > 0; index--) {
      const swapIndex = Math.floor(random() * (index + 1));
      [database.order[index], database.order[swapIndex]] = [database.order[swapIndex], database.order[index]];
    }
  }
  return { dbs: new Map([[0, db0], [2, db2]]) };
}

function storeFor(profileId) {
  if (!stores.has(profileId)) stores.set(profileId, seedStore());
  return stores.get(profileId);
}

function databaseOf(store, index, create = false) {
  if (!store.dbs.has(index) && create) store.dbs.set(index, newDatabase());
  return store.dbs.get(index);
}

function purgeExpired(database) {
  if (!database) return;
  for (const [key, entry] of [...database.keys]) {
    if (entry.expiresAt !== null && entry.expiresAt <= Date.now()) { database.keys.delete(key); database.order.splice(database.order.indexOf(key), 1); }
  }
}

const ttlMsOf = (entry) => (entry.expiresAt === null ? -1 : Math.max(0, entry.expiresAt - Date.now()));
const lengthOf = (entry) => (entry.type === "string" ? Buffer.byteLength(entry.value) : entry.value.length);

function globToRegExp(pattern) {
  let source = "";
  for (let index = 0; index < pattern.length; index++) {
    const character = pattern[index];
    if (character === "*") source += ".*";
    else if (character === "?") source += ".";
    else if (character === "[") { const end = pattern.indexOf("]", index); if (end === -1) source += "\\["; else { source += pattern.slice(index, end + 1); index = end; } }
    else source += character.replace(/[.+^${}()|\\]/g, "\\$&");
  }
  return new RegExp(`^${source}$`, "s");
}

/** redis-cli style quoting of one argument. */
function quote(text) {
  const escaped = String(text).replace(/\\/g, "\\\\").replace(/"/g, "\\\"").replace(/\n/g, "\\n").replace(/\r/g, "\\r").replace(/\t/g, "\\t");
  return `"${escaped}"`;
}

/** Splits a command line like redis-cli (double/single quotes, \", \xHH). Returns null on unbalanced quotes. */
export function splitCommandLine(line) {
  const tokens = [];
  let index = 0;
  while (index < line.length) {
    while (index < line.length && /\s/.test(line[index])) index++;
    if (index >= line.length) break;
    let token = "";
    if (line[index] === "\"") {
      index++;
      while (index < line.length && line[index] !== "\"") {
        if (line[index] === "\\" && line[index + 1] === "x" && /^[0-9a-fA-F]{2}$/.test(line.slice(index + 2, index + 4))) { token += String.fromCharCode(parseInt(line.slice(index + 2, index + 4), 16)); index += 4; continue; }
        if (line[index] === "\\" && index + 1 < line.length) { const next = line[index + 1]; token += ({ n: "\n", r: "\r", t: "\t" })[next] ?? next; index += 2; continue; }
        token += line[index++];
      }
      if (line[index] !== "\"") return null;
      index++;
    } else if (line[index] === "'") {
      index++;
      while (index < line.length && line[index] !== "'") { if (line[index] === "\\" && line[index + 1] === "'") { token += "'"; index += 2; } else token += line[index++]; }
      if (line[index] !== "'") return null;
      index++;
    } else {
      while (index < line.length && !/\s/.test(line[index])) token += line[index++];
    }
    tokens.push(token);
  }
  return tokens;
}

// ---------- edits ----------

function commandsFor(key, edits) {
  return edits.map((edit) => {
    switch (edit.op) {
      case "set": return `SET ${quote(key)} ${quote(edit.value)} KEEPTTL`;
      case "hset": return `HSET ${quote(key)} ${quote(edit.field)} ${quote(edit.value)}`;
      case "hdel": return `HDEL ${quote(key)} ${quote(edit.field)}`;
      case "lset": return `LSET ${quote(key)} ${edit.index} ${quote(edit.value)}`;
      case "rpush": return `RPUSH ${quote(key)} ${quote(edit.value)}`;
      case "sadd": return `SADD ${quote(key)} ${quote(edit.member)}`;
      case "srem": return `SREM ${quote(key)} ${quote(edit.member)}`;
      case "zadd": return `ZADD ${quote(key)} ${edit.score} ${quote(edit.member)}`;
      case "zrem": return `ZREM ${quote(key)} ${quote(edit.member)}`;
      case "xdel": return `XDEL ${quote(key)} ${quote(edit.id)}`;
      case "expire": return `PEXPIRE ${quote(key)} ${edit.ttlMs}`;
      case "persist": return `PERSIST ${quote(key)}`;
      case "unlink": return `UNLINK ${quote(key)}`;
      default: return `-- unknown edit ${edit.op}`;
    }
  });
}

function removeKey(database, key) {
  if (!database.keys.delete(key)) return;
  database.order.splice(database.order.indexOf(key), 1);
}

function applyEdits(database, key, edits) {
  for (const edit of edits) {
    const entry = database.keys.get(key);
    switch (edit.op) {
      case "set": putKey(database, key, "string", edit.value, entry ? ttlMsOf(entry) : -1); break;
      case "hset": { const pair = entry.value.find(([field]) => field === edit.field); if (pair) pair[1] = edit.value; else entry.value.push([edit.field, edit.value]); break; }
      case "hdel": entry.value = entry.value.filter(([field]) => field !== edit.field); break;
      case "lset": entry.value[edit.index] = edit.value; break;
      case "rpush": if (!entry) putKey(database, key, "list", [edit.value]); else entry.value.push(edit.value); break;
      case "sadd": if (!entry.value.includes(edit.member)) entry.value.push(edit.member); break;
      case "srem": entry.value = entry.value.filter((member) => member !== edit.member); break;
      case "zadd": { const pair = entry.value.find(([member]) => member === edit.member); if (pair) pair[1] = edit.score; else entry.value.push([edit.member, edit.score]); entry.value.sort((first, second) => first[1] - second[1]); break; }
      case "zrem": entry.value = entry.value.filter(([member]) => member !== edit.member); break;
      case "xdel": entry.value = entry.value.filter((streamEntry) => streamEntry.id !== edit.id); break;
      case "expire": entry.expiresAt = Date.now() + edit.ttlMs; break;
      case "persist": entry.expiresAt = null; break;
      case "unlink": removeKey(database, key); break;
      default: break;
    }
  }
}

// ---------- value pages ----------

function valuePage(entry, body) {
  const count = Math.min(Math.max(Number(body.count) || 500, 1), 5000);
  const cursor = Number(body.cursor) || 0;
  const matcher = body.match ? globToRegExp(body.match) : null;
  switch (entry.type) {
    case "string": {
      const text = entry.value;
      const bytes = Buffer.byteLength(text);
      const truncated = bytes > MIB;
      return { type: "string", columns: [{ name: "value", type: "string" }], rows: [[truncated ? Buffer.from(text).subarray(0, MIB).toString() : text]], ...(truncated ? { truncated: true } : {}) };
    }
    case "hash": {
      const matching = entry.value.filter(([field]) => !matcher || matcher.test(field));
      const rows = matching.slice(cursor, cursor + count);
      return { type: "hash", columns: [{ name: "field", type: "string" }, { name: "value", type: "string" }], rows, ...(cursor + count < matching.length ? { next: String(cursor + count) } : {}) };
    }
    case "set": {
      const matching = entry.value.filter((member) => !matcher || matcher.test(member));
      const rows = matching.slice(cursor, cursor + count).map((member) => [member]);
      return { type: "set", columns: [{ name: "member", type: "string" }], rows, ...(cursor + count < matching.length ? { next: String(cursor + count) } : {}) };
    }
    case "list": {
      const rows = entry.value.slice(cursor, cursor + count).map((value, offset) => [cursor + offset, value]);
      return { type: "list", columns: [{ name: "index", type: "integer" }, { name: "value", type: "string" }], rows, ...(cursor + count < entry.value.length ? { next: String(cursor + count) } : {}) };
    }
    case "zset": {
      const rows = entry.value.slice(cursor, cursor + count).map(([member, score]) => [member, score]);
      return { type: "zset", columns: [{ name: "member", type: "string" }, { name: "score", type: "double" }], rows, ...(cursor + count < entry.value.length ? { next: String(cursor + count) } : {}) };
    }
    case "stream": {
      const newestFirst = [...entry.value].reverse();
      const page = newestFirst.slice(cursor, cursor + count);
      const fieldNames = [];
      for (const streamEntry of page) for (const [field] of streamEntry.fields) if (!fieldNames.includes(field)) fieldNames.push(field);
      const rows = page.map((streamEntry) => [streamEntry.id, ...fieldNames.map((field) => streamEntry.fields.find(([name]) => name === field)?.[1] ?? null)]);
      return { type: "stream", columns: [{ name: "id", type: "string" }, ...fieldNames.map((field) => ({ name: field, type: "string" }))], rows, ...(cursor + count < newestFirst.length ? { next: String(cursor + count) } : {}) };
    }
    default: return { type: entry.type, columns: [], rows: [] };
  }
}

// ---------- console commands ----------

function runCommand(database, store, profile, tokens) {
  const name = tokens[0].toUpperCase();
  const args = tokens.slice(1);
  const arity = (minimum) => (args.length < minimum ? { error: `ERR wrong number of arguments for '${name.toLowerCase()}' command` } : null);
  const wrongType = { error: "WRONGTYPE Operation against a key holding the wrong kind of value" };
  const entryOf = (key) => { purgeExpired(database); return database.keys.get(key); };
  switch (name) {
    case "PING": return args.length ? args[0] : "PONG";
    case "ECHO": return arity(1) ?? args[0];
    case "TIME": return [String(Math.floor(Date.now() / 1000)), "123456"];
    case "DBSIZE": purgeExpired(database); return database.keys.size;
    case "INFO": return "# Server\r\nredis_version:7.2.4\r\nredis_mode:standalone\r\n# Keyspace\r\n";
    case "GET": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); if (!entry) return null; return entry.type === "string" ? entry.value : wrongType; }
    case "SET": { const failure = arity(2); if (failure) return failure; putKey(database, args[0], "string", args[1]); return "OK"; }
    case "DEL": case "UNLINK": { const failure = arity(1); if (failure) return failure; let removed = 0; for (const key of args) if (database.keys.has(key)) { removeKey(database, key); removed++; } return removed; }
    case "EXISTS": return arity(1) ?? args.filter((key) => entryOf(key)).length;
    case "TYPE": { const failure = arity(1); if (failure) return failure; return entryOf(args[0])?.type ?? "none"; }
    case "TTL": case "PTTL": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); if (!entry) return -2; const ttlMs = ttlMsOf(entry); return ttlMs < 0 ? -1 : name === "TTL" ? Math.ceil(ttlMs / 1000) : ttlMs; }
    case "INCR": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); const next = (entry ? Number(entry.value) : 0) + 1; if (Number.isNaN(next)) return { error: "ERR value is not an integer or out of range" }; putKey(database, args[0], "string", String(next), entry ? ttlMsOf(entry) : -1); return next; }
    case "KEYS": { const failure = arity(1); if (failure) return failure; purgeExpired(database); const matcher = globToRegExp(args[0]); return database.order.filter((key) => matcher.test(key)); }
    case "FLUSHDB": database.keys.clear(); database.order.length = 0; return "OK";
    case "FLUSHALL": for (const other of store.dbs.values()) { other.keys.clear(); other.order.length = 0; } return "OK";
    case "HGETALL": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); if (!entry) return { map: [] }; return entry.type === "hash" ? { map: entry.value.map(([field, value]) => [field, value]) } : wrongType; }
    case "HGET": { const failure = arity(2); if (failure) return failure; const entry = entryOf(args[0]); if (!entry) return null; return entry.type === "hash" ? entry.value.find(([field]) => field === args[1])?.[1] ?? null : wrongType; }
    case "HSET": { const failure = arity(3); if (failure) return failure; let entry = entryOf(args[0]); if (!entry) { putKey(database, args[0], "hash", []); entry = database.keys.get(args[0]); } if (entry.type !== "hash") return wrongType; let added = 0; for (let index = 1; index + 1 < args.length; index += 2) { const pair = entry.value.find(([field]) => field === args[index]); if (pair) pair[1] = args[index + 1]; else { entry.value.push([args[index], args[index + 1]]); added++; } } return added; }
    case "HLEN": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); return entry ? (entry.type === "hash" ? entry.value.length : wrongType) : 0; }
    case "LRANGE": { const failure = arity(3); if (failure) return failure; const entry = entryOf(args[0]); if (!entry) return []; if (entry.type !== "list") return wrongType; const length = entry.value.length; const start = Number(args[1]) < 0 ? length + Number(args[1]) : Number(args[1]); const stop = Number(args[2]) < 0 ? length + Number(args[2]) : Number(args[2]); return entry.value.slice(Math.max(0, start), stop + 1); }
    case "LLEN": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); return entry ? (entry.type === "list" ? entry.value.length : wrongType) : 0; }
    case "SMEMBERS": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); if (!entry) return []; return entry.type === "set" ? [...entry.value] : wrongType; }
    case "SCARD": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); return entry ? (entry.type === "set" ? entry.value.length : wrongType) : 0; }
    case "ZRANGE": { const failure = arity(3); if (failure) return failure; const entry = entryOf(args[0]); if (!entry) return []; if (entry.type !== "zset") return wrongType; const length = entry.value.length; const start = Number(args[1]) < 0 ? length + Number(args[1]) : Number(args[1]); const stop = Number(args[2]) < 0 ? length + Number(args[2]) : Number(args[2]); const slice = entry.value.slice(Math.max(0, start), stop + 1); return args.some((argument) => argument.toUpperCase() === "WITHSCORES") ? slice.map(([member, score]) => [member, score]) : slice.map(([member]) => member); }
    case "XLEN": { const failure = arity(1); if (failure) return failure; const entry = entryOf(args[0]); return entry ? (entry.type === "stream" ? entry.value.length : wrongType) : 0; }
    default: return { error: `ERR unknown command '${tokens[0]}', with args beginning with: ${args.slice(0, 3).map((argument) => `'${argument}'`).join(" ")}` };
  }
}

function commandClass(tokens) {
  const name = tokens[0].toUpperCase();
  const subcommand = tokens[1]?.toUpperCase();
  if (NEVER_ALLOWED.has(name)) return "never";
  const isReadOnlyAllowed = READ_ALLOWLIST.has(name) || (name in READ_SUBCOMMANDS && (READ_SUBCOMMANDS[name] === null || (subcommand !== undefined && READ_SUBCOMMANDS[name].has(subcommand))));
  const isDangerous = DANGEROUS.has(name) || DANGEROUS.has(`${name} ${subcommand}`);
  const isSafeDangerousSubcommand = (name === "CONFIG" && subcommand === "GET") || (name === "ACL" && ["WHOAMI", "LIST", "CAT"].includes(subcommand));
  return { readOnlyAllowed: isReadOnlyAllowed, dangerous: isDangerous && !isSafeDangerousSubcommand, name };
}

export async function handleRedisRequest(request, response, url, body, profiles, sendJson) {
  if (url.pathname === "/dev/redis-log") return sendJson(response, 200, log), true;
  if (url.pathname === "/dev/redis-reset") { stores.clear(); log.length = 0; return sendJson(response, 200, {}), true; }
  const match = /^\/api\/profiles\/([^/]+)\/redis\/(.+)$/.exec(url.pathname);
  if (!match) return false;
  const profile = profiles.find((candidate) => candidate.id === decodeURIComponent(match[1]));
  if (!profile) return sendJson(response, 404, { message: "unknown profile" }), true;
  if (profile.kind !== "redis") return sendJson(response, 422, { message: "not a Redis connection" }), true;
  const store = storeFor(profile.id);
  const endpoint = match[2];
  const query = url.searchParams;
  const databaseIndex = Number(query.get("db") ?? body.db ?? profile.database ?? 0) || 0;
  const database = databaseOf(store, databaseIndex);
  purgeExpired(database);

  if (endpoint === "databases") {
    const databases = [...store.dbs.entries()].filter(([, db]) => { purgeExpired(db); return db.keys.size > 0; })
      .map(([index, db]) => ({ index, keys: db.keys.size, expires: [...db.keys.values()].filter((entry) => entry.expiresAt !== null).length })).sort((first, second) => first.index - second.index);
    return sendJson(response, 200, { databases, count: 16 }), true;
  }
  if (endpoint === "keys") {
    const matcher = globToRegExp(query.get("match") || "*");
    const wanted = Math.min(Number(query.get("count")) || 1000, 5000);
    const order = database?.order ?? [];
    let offset = Number(query.get("cursor")) || 0;
    const keys = [];
    while (offset < order.length && keys.length < wanted) {
      const key = order[offset++];
      if (matcher.test(key)) { const entry = database.keys.get(key); keys.push({ key, type: entry.type, ttlMs: ttlMsOf(entry) }); }
    }
    const done = offset >= order.length;
    return sendJson(response, 200, { keys, cursor: done ? "0" : String(offset), done }), true;
  }
  if (endpoint === "key") {
    const key = query.get("key") ?? "";
    const entry = database?.keys.get(key);
    if (!entry) return sendJson(response, 404, { message: "key does not exist" }), true;
    const length = lengthOf(entry);
    const encodings = { string: /^\d+$/.test(entry.value) ? "int" : length > 44 ? "raw" : "embstr", hash: "listpack", list: "quicklist", set: "listpack", zset: "skiplist", stream: "stream" };
    return sendJson(response, 200, { key, type: entry.type, ttlMs: ttlMsOf(entry), length, memoryBytes: 56 + length * (entry.type === "string" ? 1 : 24), encoding: encodings[entry.type] }), true;
  }
  if (endpoint === "value") {
    const entry = database?.keys.get(body.key);
    if (!entry) return sendJson(response, 404, { message: "key does not exist" }), true;
    return sendJson(response, 200, valuePage(entry, body)), true;
  }
  if (endpoint === "edit/preview" || endpoint === "edit/apply") {
    const isApply = endpoint === "edit/apply";
    if (isApply) log.push({ kind: "apply", profileId: profile.id, body });
    const commands = commandsFor(body.key, body.edits ?? []);
    if (!isApply) return sendJson(response, 200, { commands }), true;
    if (profile.readOnly) return sendJson(response, 403, { message: `${profile.name} is read-only: edits are not allowed` }), true;
    if (profile.prod && body.confirmKey !== body.key) return sendJson(response, 428, { message: `Type the key name "${body.key}" to confirm the change on ${profile.name}`, confirmationRequired: true }), true;
    const entry = database?.keys.get(body.key);
    if ((entry?.type ?? "") !== (body.keyType ?? "")) return sendJson(response, 409, { message: `the key is a ${entry?.type ?? "missing key"}, not a ${body.keyType || "new key"}` }), true;
    applyEdits(databaseOf(store, databaseIndex, true), body.key, body.edits ?? []);
    return sendJson(response, 200, { commands }), true;
  }
  if (endpoint === "command") {
    const tokens = splitCommandLine(body.command ?? "");
    log.push({ kind: "command", profileId: profile.id, db: databaseIndex, command: body.command, confirm: body.confirm });
    const startedAt = Date.now();
    if (!tokens) return sendJson(response, 400, { message: "unbalanced quotes in the command" }), true;
    if (tokens.length === 0) return sendJson(response, 400, { message: "empty command" }), true;
    const kind = commandClass(tokens);
    if (kind === "never") return sendJson(response, 400, { message: `${tokens[0].toUpperCase()} is not supported in dbpad` }), true;
    if (profile.readOnly && !kind.readOnlyAllowed) return sendJson(response, 403, { message: `${profile.name} is read-only: ${tokens[0].toUpperCase()} is not allowed` }), true;
    if (kind.dangerous && body.confirm !== profile.name) return sendJson(response, 428, { message: `${tokens[0].toUpperCase()} can change or block the whole server: type the connection name "${profile.name}" to confirm`, confirmationRequired: true }), true;
    const reply = runCommand(databaseOf(store, databaseIndex, true), store, profile, tokens);
    return sendJson(response, 200, { reply, durationMs: Math.max(1, Date.now() - startedAt) }), true;
  }
  return sendJson(response, 404, { message: `unknown Redis endpoint: ${endpoint}` }), true;
}
