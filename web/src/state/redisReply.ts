import type { RedisReply } from "../types";
import { prettyJsonOf } from "../components/redis/redisValues";

export type ReplyScalar = null | number | string;

/** How one console reply is drawn. */
export type ReplyView =
  | { kind: "nil" }
  | { kind: "empty"; text: string }
  | { kind: "text"; text: string; prettyJson?: string }
  | { kind: "grid"; columns: string[]; rows: ReplyScalar[][] }
  | { kind: "json"; text: string }
  | { kind: "error"; message: string };

function isMapReply(reply: RedisReply): reply is { map: [RedisReply, RedisReply][] } {
  return typeof reply === "object" && reply !== null && !Array.isArray(reply) && "map" in reply;
}

function isErrorReply(reply: RedisReply): reply is { error: string } {
  return typeof reply === "object" && reply !== null && !Array.isArray(reply) && "error" in reply;
}

function isScalar(reply: RedisReply): reply is ReplyScalar {
  return reply === null || typeof reply === "number" || typeof reply === "string";
}

/** A nested reply as plain JSON (maps become objects when their keys are strings, else arrays of pairs). */
function plainJsonOf(reply: RedisReply): unknown {
  if (isScalar(reply)) return reply;
  if (Array.isArray(reply)) return reply.map(plainJsonOf);
  if (isErrorReply(reply)) return { error: reply.error };
  if (reply.map.every(([mapKey]) => typeof mapKey === "string")) {
    return Object.fromEntries(reply.map.map(([mapKey, mapValue]) => [mapKey as string, plainJsonOf(mapValue)]));
  }
  return reply.map.map(([mapKey, mapValue]) => [plainJsonOf(mapKey), plainJsonOf(mapValue)]);
}

function cellOf(reply: RedisReply): ReplyScalar {
  return isScalar(reply) ? reply : JSON.stringify(plainJsonOf(reply));
}

/**
 * The render model of a reply: null → `(nil)`; a number or string → text (a JSON string also gets a pretty form);
 * a flat array of scalars → a grid `index | value` (index counts from 0); an array of pairs, or a map → a grid
 * `key | value`; anything nested → indented JSON; `{ error }` → an error.
 */
/**
 * Commands whose RESP2 reply is a flat list of key/value pairs (`HGETALL` → field, value, field, value, …).
 * dbpad talks RESP2 like redis-cli, so these arrive flat and are drawn as a `key | value` grid.
 */
const PAIRED_REPLY_COMMANDS = new Set(["HGETALL", "CONFIG GET", "XINFO STREAM", "XINFO GROUPS", "XINFO CONSUMERS"]);
const PAIRING_FLAGS = new Set(["WITHSCORES", "WITHVALUES"]);

/** Whether `commandLine` returns its reply as flat key/value pairs (case-insensitive; quotes are not parsed). */
export function returnsFlatPairs(commandLine: string): boolean {
  const words = commandLine.trim().split(/\s+/).map((word) => word.toUpperCase());
  if (words.length === 0 || words[0] === "") return false;
  if (PAIRED_REPLY_COMMANDS.has(words[0]) || PAIRED_REPLY_COMMANDS.has(`${words[0]} ${words[1] ?? ""}`)) return true;
  return words.slice(1).some((word) => PAIRING_FLAGS.has(word));
}

function pairsOf(flatReply: ReplyScalar[]): ReplyScalar[][] {
  const pairs: ReplyScalar[][] = [];
  for (let i = 0; i + 1 < flatReply.length; i += 2) pairs.push([flatReply[i], flatReply[i + 1]]);
  return pairs;
}

/** `commandLine`, when given, lets flat pair replies (HGETALL, … WITHSCORES) show as `key | value`. */
export function replyView(reply: RedisReply, commandLine = ""): ReplyView {
  if (reply === null) return { kind: "nil" };
  if (typeof reply === "number") return { kind: "text", text: String(reply) };
  if (typeof reply === "string") {
    const prettyJson = prettyJsonOf(reply);
    return prettyJson === undefined ? { kind: "text", text: reply } : { kind: "text", text: reply, prettyJson };
  }
  if (isErrorReply(reply)) return { kind: "error", message: reply.error };
  if (isMapReply(reply)) {
    if (reply.map.length === 0) return { kind: "empty", text: "(empty map)" };
    return { kind: "grid", columns: ["key", "value"], rows: reply.map.map(([mapKey, mapValue]) => [cellOf(mapKey), cellOf(mapValue)]) };
  }
  if (reply.length === 0) return { kind: "empty", text: "(empty array)" };
  if (reply.every(isScalar) && reply.length % 2 === 0 && commandLine && returnsFlatPairs(commandLine)) {
    return { kind: "grid", columns: ["key", "value"], rows: pairsOf(reply as ReplyScalar[]) };
  }
  if (reply.every(isScalar)) {
    return { kind: "grid", columns: ["index", "value"], rows: reply.map((element, index) => [index, element as ReplyScalar]) };
  }
  const isPairList = reply.every((element) => Array.isArray(element) && element.length === 2 && element.every(isScalar));
  if (isPairList) {
    return { kind: "grid", columns: ["key", "value"], rows: (reply as ReplyScalar[][]).map(([pairKey, pairValue]) => [pairKey, pairValue]) };
  }
  return { kind: "json", text: JSON.stringify(plainJsonOf(reply), null, 2) };
}

/** Plain text of a reply for "copy" (grids as TSV, nil as `(nil)`). */
export function replyCopyText(reply: RedisReply, commandLine = ""): string {
  const view = replyView(reply, commandLine);
  switch (view.kind) {
    case "nil": return "(nil)";
    case "empty": return view.text;
    case "text": return view.text;
    case "json": return view.text;
    case "error": return view.message;
    case "grid": return view.rows.map((row) => row.map((cell) => (cell === null ? "" : String(cell))).join("\t")).join("\n");
  }
}
