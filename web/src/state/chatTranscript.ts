/** The displayed chat, built from the stream's events. Pure: no signals, no requests. */
import type { ChatStreamEvent, SavedChatTurn } from "../types";

export interface ChatToolCall {
  id: string;
  name: string;
  connection: string;
  production: boolean;
  database: string;
  sql: string;
  detail: string;
  /** "interrupted": the turn ended before a result arrived. */
  status: "running" | "finished" | "interrupted";
  error: string;
  rows: number;
  incomplete: string;
  durationMs: number;
}

export type AssistantPart = { kind: "text"; text: string } | { kind: "tool"; toolCall: ChatToolCall };

export interface ChatTurn {
  key: number;
  userText: string;
  parts: AssistantPart[];
  /** "stopped" and "failed" turns are not kept in the conversation. */
  status: "running" | "done" | "stopped" | "failed";
  notice: string;
  errorMessage: string;
}

export function newTurn(key: number, userText: string): ChatTurn {
  return { key, userText, parts: [], status: "running", notice: "", errorMessage: "" };
}

function settleOpenTools(parts: AssistantPart[]): AssistantPart[] {
  return parts.map((part) => (part.kind === "tool" && part.toolCall.status === "running"
    ? { kind: "tool", toolCall: { ...part.toolCall, status: "interrupted" } } : part));
}

export function failTurn(turn: ChatTurn, errorMessage: string, stopped = false): ChatTurn {
  if (turn.status !== "running") return turn;
  return { ...turn, parts: settleOpenTools(turn.parts), status: stopped ? "stopped" : "failed", errorMessage };
}

function appendText(parts: AssistantPart[], text: string): AssistantPart[] {
  const lastPart = parts[parts.length - 1];
  if (lastPart?.kind === "text") return [...parts.slice(0, -1), { kind: "text", text: lastPart.text + text }];
  return [...parts, { kind: "text", text }];
}

export function applyChatEvent(turn: ChatTurn, chatEvent: ChatStreamEvent): ChatTurn {
  if (turn.status !== "running") return turn;
  switch (chatEvent.type) {
    case "text":
      return chatEvent.text ? { ...turn, parts: appendText(turn.parts, chatEvent.text) } : turn;
    case "tool": {
      const toolCall: ChatToolCall = {
        id: chatEvent.id, name: chatEvent.name, connection: chatEvent.connection ?? "", production: chatEvent.production ?? false,
        database: chatEvent.database ?? "", sql: chatEvent.sql ?? "", detail: chatEvent.detail ?? "",
        status: "running", error: "", rows: 0, incomplete: "", durationMs: 0,
      };
      return { ...turn, parts: [...turn.parts, { kind: "tool", toolCall }] };
    }
    case "toolResult":
      return {
        ...turn,
        parts: turn.parts.map((part) => (
          part.kind === "tool" && part.toolCall.id === chatEvent.id && part.toolCall.status === "running"
            ? {
              kind: "tool",
              toolCall: {
                ...part.toolCall, status: "finished", error: chatEvent.error ?? "", rows: chatEvent.rows ?? 0,
                incomplete: chatEvent.incomplete ?? "", durationMs: chatEvent.durationMs ?? 0,
              },
            }
            : part
        )),
      };
    case "done":
      return { ...turn, parts: settleOpenTools(turn.parts), status: "done", notice: chatEvent.notice ?? "" };
    case "error":
      return failTurn(turn, chatEvent.message, chatEvent.stopped === true);
    default:
      return turn;
  }
}

/** True before the first output and between tool calls; a running tool row shows its own progress. */
export function isAwaitingOutput(turn: ChatTurn): boolean {
  if (turn.status !== "running") return false;
  const lastPart = turn.parts[turn.parts.length - 1];
  if (!lastPart) return true;
  return lastPart.kind === "tool" && turn.parts.every((part) => part.kind !== "tool" || part.toolCall.status !== "running");
}

/** A saved turn shown again, through the same steps as when it streamed. Only finished turns are saved. */
export function savedTurn(key: number, saved: SavedChatTurn): ChatTurn {
  const turn = saved.events.reduce(applyChatEvent, newTurn(key, saved.text));
  return turn.status === "running" ? applyChatEvent(turn, { type: "done" }) : turn;
}
