import { describe, expect, it } from "vitest";
import { replyCopyText, replyView, returnsFlatPairs } from "./redisReply";

describe("replyView", () => {
  it("renders null as nil", () => {
    expect(replyView(null)).toEqual({ kind: "nil" });
  });
  it("renders numbers and strings as text, with a pretty form for JSON strings", () => {
    expect(replyView(42)).toEqual({ kind: "text", text: "42" });
    expect(replyView("PONG")).toEqual({ kind: "text", text: "PONG" });
    expect(replyView("{\"a\":1}")).toEqual({ kind: "text", text: "{\"a\":1}", prettyJson: "{\n  \"a\": 1\n}" });
    expect(replyView("12")).toEqual({ kind: "text", text: "12" });
  });
  it("renders a flat array of scalars as an index/value grid", () => {
    expect(replyView(["a", 2, null])).toEqual({ kind: "grid", columns: ["index", "value"], rows: [[0, "a"], [1, 2], [2, null]] });
  });
  it("renders a map as a key/value grid", () => {
    expect(replyView({ map: [["name", "Rahul"], ["age", 30]] })).toEqual({
      kind: "grid", columns: ["key", "value"], rows: [["name", "Rahul"], ["age", 30]],
    });
  });
  it("renders an array of pairs as a key/value grid", () => {
    expect(replyView([["alice", "10"], ["bob", "20"]])).toEqual({
      kind: "grid", columns: ["key", "value"], rows: [["alice", "10"], ["bob", "20"]],
    });
  });
  it("puts nested values of a map into one cell as JSON", () => {
    const view = replyView({ map: [["tags", ["a", "b"]]] });
    expect(view).toEqual({ kind: "grid", columns: ["key", "value"], rows: [["tags", "[\"a\",\"b\"]"]] });
  });
  it("renders nested arrays as indented JSON", () => {
    expect(replyView([["a", ["b"]], "c"])).toEqual({ kind: "json", text: JSON.stringify([["a", ["b"]], "c"], null, 2) });
    expect(replyView([{ map: [["k", "v"]] }])).toEqual({ kind: "json", text: JSON.stringify([{ k: "v" }], null, 2) });
  });
  it("renders empty collections and errors", () => {
    expect(replyView([])).toEqual({ kind: "empty", text: "(empty array)" });
    expect(replyView({ map: [] })).toEqual({ kind: "empty", text: "(empty map)" });
    expect(replyView({ error: "ERR unknown command" })).toEqual({ kind: "error", message: "ERR unknown command" });
  });
  it("copies grids as TSV", () => {
    expect(replyCopyText({ map: [["a", 1]] })).toBe("a\t1");
    expect(replyCopyText(null)).toBe("(nil)");
  });
});

describe("flat pair replies (RESP2)", () => {
  it("draws HGETALL's flat field/value list as key | value", () => {
    expect(replyView(["name", "Rahul", "age", 31], "hgetall user:1")).toEqual({
      kind: "grid", columns: ["key", "value"], rows: [["name", "Rahul"], ["age", 31]],
    });
  });
  it("pairs CONFIG GET and WITHSCORES, but not plain lists", () => {
    expect(returnsFlatPairs("CONFIG GET maxmemory*")).toBe(true);
    expect(returnsFlatPairs("ZRANGE leaderboard 0 -1 WITHSCORES")).toBe(true);
    expect(returnsFlatPairs("HRANDFIELD user:1 2 WITHVALUES")).toBe(true);
    expect(returnsFlatPairs("LRANGE queue:jobs 0 -1")).toBe(false);
    expect(returnsFlatPairs("CONFIG SET maxmemory 1")).toBe(false);
    expect(replyView(["a", "b"], "SMEMBERS tags:1")).toEqual({ kind: "grid", columns: ["index", "value"], rows: [[0, "a"], [1, "b"]] });
  });
  it("keeps an odd-length reply as a list", () => {
    expect(replyView(["a", "b", "c"], "HGETALL broken")).toEqual({ kind: "grid", columns: ["index", "value"], rows: [[0, "a"], [1, "b"], [2, "c"]] });
  });
});
