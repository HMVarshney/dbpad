import type { CellValue, Column, RedisEdit, RedisType } from "../types";
import { pendingChangeCount, type PendingEdits } from "./edits";

/** A TTL change waiting in the key tab (`expire` in milliseconds, or `persist` = no expiry). */
export type PendingTtl = { op: "persist" } | { op: "expire"; ttlMs: number };

export interface RedisPendingInput {
  keyType: RedisType;
  columns: readonly Column[];
  /** The loaded rows of the grid (the pending cell edits refer to their indexes). */
  rows: readonly CellValue[][];
  pending: PendingEdits;
  /** String keys: the new value, undefined when the value was not changed. */
  stringDraft?: string;
  ttl?: PendingTtl;
}

export interface RedisEditBuild { edits: RedisEdit[]; problems: string[] }

const VALUE_COLUMN_INDEX = 1;

/** Columns whose cells the grid may edit in place, per key type (hash value, list value, zset score). */
export function editableColumnIndexes(keyType: RedisType): number[] {
  switch (keyType) {
    case "hash": case "list": case "zset": return [VALUE_COLUMN_INDEX];
    default: return [];
  }
}

/** Key types that support adding elements with "+" (a stream entry cannot be added: the contract has no XADD). */
export function supportsAdd(keyType: RedisType): boolean {
  return keyType === "hash" || keyType === "list" || keyType === "set" || keyType === "zset";
}

/** Key types that support removing rows with "−" (a list has no LREM in the contract). */
export function supportsRemove(keyType: RedisType): boolean {
  return keyType === "hash" || keyType === "set" || keyType === "zset" || keyType === "stream";
}

function textOf(cellValue: CellValue | undefined): string | undefined {
  if (cellValue === null || cellValue === undefined) return undefined;
  return typeof cellValue === "object" ? JSON.stringify(cellValue) : String(cellValue);
}

function parseScore(cellValue: CellValue | undefined): number | undefined {
  const scoreText = textOf(cellValue)?.trim();
  if (scoreText === undefined || scoreText === "") return undefined;
  const score = Number(scoreText);
  return Number.isNaN(score) ? undefined : score;
}

/**
 * The commands for everything pending in a key tab: edited cells, removed rows, added rows (in this order), then the
 * string value and the TTL. `problems` lists what cannot be sent (blank names, scores that are not numbers); the
 * caller refuses to preview/apply while there are any.
 */
export function buildRedisEdits(input: RedisPendingInput): RedisEditBuild {
  const { keyType, rows, pending } = input;
  const edits: RedisEdit[] = [];
  const problems: string[] = [];

  const updatedRowIndexes = [...pending.updatedCells.keys()]
    .filter((rowIndex) => !pending.deletedRows.has(rowIndex))
    .sort((firstIndex, secondIndex) => firstIndex - secondIndex);
  for (const rowIndex of updatedRowIndexes) {
    const row = rows[rowIndex];
    const updatedCells = pending.updatedCells.get(rowIndex);
    if (!row || !updatedCells) continue;
    const newValue = updatedCells.get(VALUE_COLUMN_INDEX);
    if (newValue === undefined) continue;
    if (keyType === "hash") {
      const newText = textOf(newValue);
      if (newText === undefined) problems.push(`Field "${textOf(row[0])}": a Redis value cannot be NULL.`);
      else edits.push({ op: "hset", field: textOf(row[0]) ?? "", value: newText });
    } else if (keyType === "list") {
      const newText = textOf(newValue);
      if (newText === undefined) problems.push(`Element ${textOf(row[0])}: a Redis value cannot be NULL.`);
      else edits.push({ op: "lset", index: Number(row[0]), value: newText });
    } else if (keyType === "zset") {
      const score = parseScore(newValue);
      if (score === undefined) problems.push(`Member "${textOf(row[0])}": "${textOf(newValue) ?? ""}" is not a number.`);
      else edits.push({ op: "zadd", member: textOf(row[0]) ?? "", score });
    }
  }

  for (const rowIndex of [...pending.deletedRows].sort((firstIndex, secondIndex) => firstIndex - secondIndex)) {
    const row = rows[rowIndex];
    if (!row) continue;
    const identity = textOf(row[0]) ?? "";
    if (keyType === "hash") edits.push({ op: "hdel", field: identity });
    else if (keyType === "set") edits.push({ op: "srem", member: identity });
    else if (keyType === "zset") edits.push({ op: "zrem", member: identity });
    else if (keyType === "stream") edits.push({ op: "xdel", id: identity });
  }

  for (const draftRow of pending.newRows) {
    const firstText = textOf(draftRow.cells.get(0));
    const secondText = textOf(draftRow.cells.get(VALUE_COLUMN_INDEX));
    if (keyType === "hash") {
      if (firstText === undefined || firstText === "") problems.push("A new hash field needs a name.");
      else edits.push({ op: "hset", field: firstText, value: secondText ?? "" });
    } else if (keyType === "list") {
      edits.push({ op: "rpush", value: secondText ?? firstText ?? "" });
    } else if (keyType === "set") {
      if (firstText === undefined || firstText === "") problems.push("A new set member cannot be empty.");
      else edits.push({ op: "sadd", member: firstText });
    } else if (keyType === "zset") {
      const score = parseScore(draftRow.cells.get(VALUE_COLUMN_INDEX));
      if (firstText === undefined || firstText === "") problems.push("A new sorted-set member needs a name.");
      else if (score === undefined) problems.push(`Member "${firstText}": "${secondText ?? ""}" is not a number.`);
      else edits.push({ op: "zadd", member: firstText, score });
    }
  }

  if (input.stringDraft !== undefined) edits.push({ op: "set", value: input.stringDraft });
  if (input.ttl) edits.push(input.ttl.op === "persist" ? { op: "persist" } : { op: "expire", ttlMs: input.ttl.ttlMs });
  return { edits, problems };
}

/** The number shown in the pending-changes bar. */
export function redisPendingCount(input: Pick<RedisPendingInput, "pending" | "stringDraft" | "ttl">): number {
  return pendingChangeCount(input.pending) + (input.stringDraft !== undefined ? 1 : 0) + (input.ttl ? 1 : 0);
}
