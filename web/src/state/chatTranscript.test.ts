import { describe, expect, it } from "vitest";
import type { ChatStreamEvent } from "../types";
import { applyChatEvent, isAwaitingOutput, newTurn, savedTurn, type ChatTurn } from "./chatTranscript";

const toolEvent = (id: string, name = "run_query"): ChatStreamEvent => ({
  type: "tool", id, name, connection: "Orders", production: false, database: "main", sql: `select ${id}`,
});
const play = (events: ChatStreamEvent[], turn: ChatTurn = newTurn(1, "question")): ChatTurn => events.reduce(applyChatEvent, turn);
const statusesOf = (turn: ChatTurn) => turn.parts.flatMap((part) => (part.kind === "tool" ? [part.toolCall.status] : []));

describe("chat transcript", () => {
  it("appends text deltas and starts a new text after a tool", () => {
    const turn = play([
      { type: "started", conversationId: "one" }, { type: "text", text: "Let me " }, { type: "text", text: "look." },
      toolEvent("a"), { type: "text", text: "Done." },
    ]);
    expect(turn.parts.map((part) => (part.kind === "text" ? part.text : part.toolCall.id))).toEqual(["Let me look.", "a", "Done."]);
  });

  it("matches results of parallel tools by id", () => {
    const turn = play([
      toolEvent("a"), toolEvent("b"),
      { type: "toolResult", id: "b", error: "", rows: 7, durationMs: 12 },
    ]);
    expect(statusesOf(turn)).toEqual(["running", "finished"]);
    const finished = play([{ type: "toolResult", id: "a", error: "boom", durationMs: 3 }, { type: "done", notice: "cut short" }], turn);
    expect(finished.parts.map((part) => part.kind === "tool" && [part.toolCall.error, part.toolCall.rows])).toEqual([["boom", 0], ["", 7]]);
    expect([finished.status, finished.notice]).toEqual(["done", "cut short"]);
  });

  it("marks an error and a stop as not kept and settles open tools", () => {
    const failed = play([{ type: "text", text: "partial" }, toolEvent("a"), { type: "error", message: "overloaded", stopped: false }]);
    expect([failed.status, failed.errorMessage]).toEqual(["failed", "overloaded"]);
    expect(statusesOf(failed)).toEqual(["interrupted"]);
    expect(failed.parts[0]).toEqual({ kind: "text", text: "partial" });
    expect(play([toolEvent("a"), { type: "error", message: "stopped", stopped: true }]).status).toBe("stopped");
  });

  it("ignores lines after the turn ended", () => {
    const turn = play([{ type: "done" }, { type: "text", text: "late" }, toolEvent("a"), { type: "error", message: "late" }]);
    expect([turn.status, turn.parts.length]).toEqual(["done", 0]);
  });

  it("waits visibly before the first output and between tool calls", () => {
    expect(isAwaitingOutput(newTurn(1, "q"))).toBe(true);
    expect(isAwaitingOutput(play([{ type: "text", text: "a" }]))).toBe(false);
    expect(isAwaitingOutput(play([toolEvent("a")]))).toBe(false);
    const answered = play([toolEvent("a"), toolEvent("b"), { type: "toolResult", id: "b" }]);
    expect(isAwaitingOutput(answered)).toBe(false);
    expect(isAwaitingOutput(play([{ type: "toolResult", id: "a" }], answered))).toBe(true);
    expect(isAwaitingOutput(play([{ type: "done" }]))).toBe(false);
  });
});

describe("saved turns", () => {
  it("shows the same transcript as the stream did", () => {
    const events: ChatStreamEvent[] = [{ type: "text", text: "a" }, toolEvent("t"), { type: "toolResult", id: "t", rows: 2 }, { type: "done", notice: "cut" }];
    expect(savedTurn(1, { text: "question", events })).toEqual(play(events));
  });

  it("is finished even without a final line, and fills what the server leaves out", () => {
    const turn = savedTurn(1, { text: "q", events: [{ type: "tool", id: "t", name: "list_connections" }] });
    expect(turn.status).toBe("done");
    expect(turn.parts[0]).toMatchObject({ toolCall: { connection: "", database: "", production: false, status: "interrupted" } });
  });
});
