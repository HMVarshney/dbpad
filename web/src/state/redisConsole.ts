import { signal, type Signal } from "@preact/signals";
import { ApiError, runRedisCommand } from "../api";
import { commandsAtSelection, dangerousCommandMessage, runnableCommandLines } from "./redisConsoleModel";
import type { RedisReply } from "../types";
import { typedConfirmDialog } from "./dialogs";
import { editorViewFor } from "./editorRegistry";
import { findProfile, historyVersion, tabRemovedListeners, type EditorTab } from "./store";

/** One line of a Redis console's output. */
export interface RedisOutputEntry {
  id: string;
  command: string;
  /** The database index the command ran on. */
  database: string;
  status: "running" | "done" | "error";
  durationMs?: number;
  reply?: RedisReply;
  /** A request that never produced a reply: refused (403, 400), not confirmed, unreachable. */
  error?: string;
}

export interface RedisConsoleState {
  entries: Signal<RedisOutputEntry[]>;
  running: Signal<boolean>;
}

const MAX_OUTPUT_ENTRIES = 200;
const consoleStates = new Map<string, RedisConsoleState>();

export function redisConsoleFor(tabId: string): RedisConsoleState {
  let state = consoleStates.get(tabId);
  if (!state) {
    state = { entries: signal<RedisOutputEntry[]>([]), running: signal(false) };
    consoleStates.set(tabId, state);
  }
  return state;
}

tabRemovedListeners.push((tabId) => { consoleStates.delete(tabId); });

export function clearRedisOutput(tabId: string): void {
  redisConsoleFor(tabId).entries.value = [];
}

function updateEntry(state: RedisConsoleState, entryId: string, changes: Partial<RedisOutputEntry>): void {
  state.entries.value = state.entries.peek().map((entry) => (entry.id === entryId ? { ...entry, ...changes } : entry));
}

/** What one command did: whether Run all should go on with the next line. */
type CommandOutcome = "continue" | "stop";

async function runOneCommand(editorTab: EditorTab, state: RedisConsoleState, command: string): Promise<CommandOutcome> {
  const profile = findProfile(editorTab.profileId);
  const database = editorTab.database || profile?.database || "0";
  const entry: RedisOutputEntry = { id: crypto.randomUUID(), command, database, status: "running" };
  state.entries.value = [entry, ...state.entries.peek()].slice(0, MAX_OUTPUT_ENTRIES);
  let confirm: string | undefined;
  for (;;) {
    try {
      const result = await runRedisCommand(editorTab.profileId, database, command, confirm);
      updateEntry(state, entry.id, { status: "done", reply: result.reply, durationMs: result.durationMs });
      return "continue"; // a Redis error reply ({ error }) is an answer like any other
    } catch (requestError) {
      const needsConfirmation = requestError instanceof ApiError && requestError.status === 428 && confirm === undefined;
      if (needsConfirmation && profile) {
        const confirmed = await typedConfirmDialog({
          title: "Run a dangerous command?",
          message: `${dangerousCommandMessage(command)}\n\n${command}`,
          confirmLabel: "Run",
          typedText: profile.name,
        });
        if (confirmed) { confirm = profile.name; continue; }
        updateEntry(state, entry.id, { status: "error", error: "Not run: the confirmation was cancelled." });
        return "stop";
      }
      updateEntry(state, entry.id, { status: "error", error: requestError instanceof Error ? requestError.message : String(requestError) });
      return "stop";
    }
  }
}

/** Runs the commands in order; stops at the first one that is refused or not confirmed (Redis `{ error }` replies don't stop it). */
export async function runRedisCommands(editorTab: EditorTab, commands: readonly string[]): Promise<void> {
  const state = redisConsoleFor(editorTab.id);
  if (state.running.peek() || commands.length === 0) return;
  state.running.value = true;
  try {
    for (const command of commands) {
      const outcome = await runOneCommand(editorTab, state, command);
      historyVersion.value += 1;
      if (outcome === "stop") break;
    }
  } finally {
    state.running.value = false;
  }
}

/** Cmd+Enter: the selected lines, or the line of the cursor. */
export async function runRedisAtCursor(editorTab: EditorTab): Promise<void> {
  const editorView = editorViewFor(editorTab.id);
  if (!editorView) return;
  const selectionRange = editorView.state.selection.main;
  await runRedisCommands(editorTab, commandsAtSelection(editorView.state.doc.toString(), { from: selectionRange.from, to: selectionRange.to }));
}

/** Run all: every non-empty line that does not start with `#`. */
export async function runRedisAll(editorTab: EditorTab): Promise<void> {
  const editorView = editorViewFor(editorTab.id);
  if (!editorView) return;
  await runRedisCommands(editorTab, runnableCommandLines(editorView.state.doc.toString()));
}
