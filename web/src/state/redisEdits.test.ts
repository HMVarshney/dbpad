import { describe, expect, it } from "vitest";
import type { CellValue, Column } from "../types";
import { emptyPendingEdits, withCellValue, withNewRow, withRowsDeleted, type PendingEdits } from "./edits";
import { buildRedisEdits, editableColumnIndexes, redisPendingCount, supportsAdd, supportsRemove } from "./redisEdits";

const twoColumns: Column[] = [{ name: "field", type: "string" }, { name: "value", type: "string" }];

function editedCell(pending: PendingEdits, rows: CellValue[][], rowIndex: number, columnIndex: number, newValue: CellValue): PendingEdits {
  return withCellValue(pending, rows, rowIndex, columnIndex, newValue);
}

function addedRow(pending: PendingEdits, rows: CellValue[][], cells: [number, CellValue][]): PendingEdits {
  let next = withNewRow(pending);
  const rowIndex = rows.length + next.newRows.length - 1;
  for (const [columnIndex, cellValue] of cells) next = withCellValue(next, rows, rowIndex, columnIndex, cellValue);
  return next;
}

describe("buildRedisEdits", () => {
  const hashRows: CellValue[][] = [["name", "Rahul"], ["city", "Pune"], ["old", "x"]];

  it("turns an edited hash value into HSET", () => {
    const pending = editedCell(emptyPendingEdits(), hashRows, 0, 1, "Rahul K");
    expect(buildRedisEdits({ keyType: "hash", columns: twoColumns, rows: hashRows, pending })).toEqual({
      edits: [{ op: "hset", field: "name", value: "Rahul K" }], problems: [],
    });
  });

  it("orders edits, removals, additions, then the string value and the TTL", () => {
    let pending = editedCell(emptyPendingEdits(), hashRows, 1, 1, "Mumbai");
    pending = withRowsDeleted(pending, hashRows.length, 2, 2);
    pending = addedRow(pending, hashRows, [[0, "zip"], [1, "411001"]]);
    expect(buildRedisEdits({ keyType: "hash", columns: twoColumns, rows: hashRows, pending, ttl: { op: "expire", ttlMs: 60_000 } }).edits).toEqual([
      { op: "hset", field: "city", value: "Mumbai" },
      { op: "hdel", field: "old" },
      { op: "hset", field: "zip", value: "411001" },
      { op: "expire", ttlMs: 60_000 },
    ]);
  });

  it("does not update a row that is also removed", () => {
    let pending = editedCell(emptyPendingEdits(), hashRows, 2, 1, "y");
    pending = withRowsDeleted(pending, hashRows.length, 2, 2);
    expect(buildRedisEdits({ keyType: "hash", columns: twoColumns, rows: hashRows, pending }).edits).toEqual([{ op: "hdel", field: "old" }]);
  });

  it("reports a hash field without a name and a NULL value", () => {
    let pending = addedRow(emptyPendingEdits(), hashRows, [[1, "v"]]);
    pending = editedCell(pending, hashRows, 0, 1, null);
    const { edits, problems } = buildRedisEdits({ keyType: "hash", columns: twoColumns, rows: hashRows, pending });
    expect(edits).toEqual([]);
    expect(problems).toEqual(["Field \"name\": a Redis value cannot be NULL.", "A new hash field needs a name."]);
  });

  it("uses LSET with the element's index and RPUSH for additions", () => {
    const listRows: CellValue[][] = [[0, "a"], [1, "b"]];
    let pending = editedCell(emptyPendingEdits(), listRows, 1, 1, "B");
    pending = addedRow(pending, listRows, [[1, "c"]]);
    expect(buildRedisEdits({ keyType: "list", columns: twoColumns, rows: listRows, pending }).edits).toEqual([
      { op: "lset", index: 1, value: "B" }, { op: "rpush", value: "c" },
    ]);
  });

  it("uses SADD and SREM for sets", () => {
    const setRows: CellValue[][] = [["a"], ["b"]];
    let pending = withRowsDeleted(emptyPendingEdits(), setRows.length, 0, 0);
    pending = addedRow(pending, setRows, [[0, "c"]]);
    expect(buildRedisEdits({ keyType: "set", columns: [{ name: "member", type: "string" }], rows: setRows, pending }).edits).toEqual([
      { op: "srem", member: "a" }, { op: "sadd", member: "c" },
    ]);
  });

  it("sends zset scores as numbers and rejects scores that are not numbers", () => {
    const zsetRows: CellValue[][] = [["alice", 10], ["bob", 20]];
    let pending = editedCell(emptyPendingEdits(), zsetRows, 0, 1, "12.5");
    expect(buildRedisEdits({ keyType: "zset", columns: twoColumns, rows: zsetRows, pending }).edits).toEqual([{ op: "zadd", member: "alice", score: 12.5 }]);
    pending = editedCell(emptyPendingEdits(), zsetRows, 1, 1, "abc");
    const bad = buildRedisEdits({ keyType: "zset", columns: twoColumns, rows: zsetRows, pending });
    expect(bad.edits).toEqual([]);
    expect(bad.problems).toEqual(["Member \"bob\": \"abc\" is not a number."]);
    pending = addedRow(emptyPendingEdits(), zsetRows, [[0, "carol"], [1, "7"]]);
    expect(buildRedisEdits({ keyType: "zset", columns: twoColumns, rows: zsetRows, pending }).edits).toEqual([{ op: "zadd", member: "carol", score: 7 }]);
  });

  it("uses ZREM and XDEL for removals", () => {
    const rows: CellValue[][] = [["alice", 10]];
    expect(buildRedisEdits({ keyType: "zset", columns: twoColumns, rows, pending: withRowsDeleted(emptyPendingEdits(), 1, 0, 0) }).edits).toEqual([{ op: "zrem", member: "alice" }]);
    const streamRows: CellValue[][] = [["1-0", "x"]];
    expect(buildRedisEdits({ keyType: "stream", columns: twoColumns, rows: streamRows, pending: withRowsDeleted(emptyPendingEdits(), 1, 0, 0) }).edits).toEqual([{ op: "xdel", id: "1-0" }]);
  });

  it("sends a changed string as SET and persist for no expiry", () => {
    const { edits } = buildRedisEdits({
      keyType: "string", columns: [{ name: "value", type: "string" }], rows: [["old"]], pending: emptyPendingEdits(),
      stringDraft: "new", ttl: { op: "persist" },
    });
    expect(edits).toEqual([{ op: "set", value: "new" }, { op: "persist" }]);
  });
});

describe("redis edit capabilities", () => {
  it("lists what each type allows", () => {
    expect(editableColumnIndexes("hash")).toEqual([1]);
    expect(editableColumnIndexes("set")).toEqual([]);
    expect(supportsAdd("stream")).toBe(false);
    expect(supportsAdd("list")).toBe(true);
    expect(supportsRemove("list")).toBe(false);
    expect(supportsRemove("hash")).toBe(true);
  });
  it("counts pending changes including the string value and the TTL", () => {
    const pending = withRowsDeleted(emptyPendingEdits(), 3, 0, 1);
    expect(redisPendingCount({ pending, stringDraft: "x", ttl: { op: "persist" } })).toBe(4);
    expect(redisPendingCount({ pending: emptyPendingEdits() })).toBe(0);
  });
});
