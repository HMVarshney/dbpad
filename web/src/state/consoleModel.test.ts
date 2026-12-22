import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  Autosaver, consoleNameProblem, consoleTabTitle, isBlankConsoleText, isDdlTitle, planConsoleMigration,
  type SaveOutcome, type SaveStatus,
} from "./consoleModel";
import type { PersistedTab } from "./tabModel";

describe("whitespace-only rule", () => {
  it("treats empty and whitespace-only text as blank", () => {
    for (const text of ["", " ", "\n\n", " \t\r\n ", "\u00a0\u2003"]) expect(isBlankConsoleText(text)).toBe(true);
  });
  it("keeps anything with content, even only a comment", () => {
    for (const text of ["select 1", "-- note", "  x  ", "\n;\n"]) expect(isBlankConsoleText(text)).toBe(false);
  });
});

describe("title rules", () => {
  it("a saved console's tab shows its name, an unsaved DDL tab keeps its own title", () => {
    expect(consoleTabTitle("console_3", "ignored")).toBe("console_3");
    expect(consoleTabTitle(undefined, "orders DDL")).toBe("orders DDL");
    expect(isDdlTitle("orders DDL")).toBe(true);
    expect(isDdlTitle("console_1")).toBe(false);
  });
  it("accepts good names and rejects what the server rejects", () => {
    expect(consoleNameProblem("orders report")).toBe("");
    expect(consoleNameProblem("report.sql")).toBe("");
    expect(consoleNameProblem("é".repeat(100))).toBe("");
    for (const badName of ["", "   ", "../x", "a/b", "a\\b", ".hidden", "x..y", "tab\tname", "a".repeat(101)]) {
      expect(consoleNameProblem(badName), badName).not.toBe("");
    }
  });
});

describe("planConsoleMigration", () => {
  const consoleTab = (id: string, extra: Partial<PersistedTab> = {}): PersistedTab => ({
    id, profileId: "p", database: "db", title: `console ${id}`, kind: "console", ...extra,
  });
  const sqlByTab: Record<string, string> = { a: "select 1", b: "  \n", c: "select 3", d: "select 4", e: "select 5", f: "" };
  const readSql = (tabId: string) => sqlByTab[tabId] ?? "";

  it("drops empty console tabs and converts the others, in order", () => {
    const plan = planConsoleMigration([consoleTab("a"), consoleTab("b"), consoleTab("c")], readSql);
    expect(plan).toEqual({ dropTabIds: ["b"], convertTabIds: ["a", "c"] });
  });
  it("leaves table tabs, DDL tabs and already converted tabs alone", () => {
    const table = { objectKind: "table" as const, schema: "public", name: "t", where: "", orderBy: "" };
    const plan = planConsoleMigration([
      consoleTab("a", { kind: "table", table }),
      consoleTab("c", { title: "orders DDL" }),
      consoleTab("d", { consoleId: "abc" }),
      consoleTab("e"),
      consoleTab("f"),
    ], readSql);
    expect(plan).toEqual({ dropTabIds: ["f"], convertTabIds: ["e"] });
  });
  it("leaves Redis key tabs alone", () => {
    const plan = planConsoleMigration([consoleTab("a", { kind: "redisKey", redisKey: { key: "k" } })], readSql);
    expect(plan).toEqual({ dropTabIds: [], convertTabIds: [] });
  });
  it("is empty when nothing is left to migrate", () => {
    expect(planConsoleMigration([], readSql)).toEqual({ dropTabIds: [], convertTabIds: [] });
  });
});

describe("Autosaver", () => {
  let currentText = "";
  let saves: string[] = [];
  let fallbacks: (string | null)[] = [];
  let statuses: SaveStatus[] = [];
  let outcomes: (SaveOutcome | Error)[] = [];
  let saveGate: Promise<void> | undefined;

  const createSaver = () => new Autosaver({
    readText: () => currentText,
    save: async (text) => {
      saves.push(text);
      if (saveGate) await saveGate;
      const outcome = outcomes.shift() ?? "saved";
      if (outcome instanceof Error) throw outcome;
      return outcome;
    },
    persistFallback: (text) => { fallbacks.push(text); },
    onStatus: (status) => { statuses.push(status); },
    debounceMs: 500,
    retryDelaysMs: [1000, 2000],
  });
  const type = (saver: Autosaver, text: string) => { currentText = text; saver.touch(); };

  beforeEach(() => {
    vi.useFakeTimers();
    currentText = ""; saves = []; fallbacks = []; statuses = []; outcomes = []; saveGate = undefined;
  });
  afterEach(() => { vi.useRealTimers(); });

  it("saves 500 ms after typing stops, once, and shows saving then saved", async () => {
    const saver = createSaver();
    type(saver, "s");
    await vi.advanceTimersByTimeAsync(300);
    type(saver, "se");
    await vi.advanceTimersByTimeAsync(300);
    type(saver, "sel");
    await vi.advanceTimersByTimeAsync(499);
    expect(saves).toEqual([]);
    await vi.advanceTimersByTimeAsync(2);
    expect(saves).toEqual(["sel"]);
    expect(saver.status).toBe("saved");
    expect(statuses).toEqual(["saving", "saved"]);
    expect(fallbacks.at(-1)).toBeNull();
  });

  it("flush saves immediately and cancels the pending timer", async () => {
    const saver = createSaver();
    type(saver, "select 1");
    expect(await saver.flush()).toBe(true);
    expect(saves).toEqual(["select 1"]);
    await vi.advanceTimersByTimeAsync(2000);
    expect(saves).toEqual(["select 1"]);
  });

  it("flush with nothing unsaved does not call the server", async () => {
    const saver = createSaver();
    expect(await saver.flush()).toBe(true);
    expect(saves).toEqual([]);
  });

  it("text typed while a save is in flight is saved afterwards (never overlapping saves)", async () => {
    let release: () => void = () => undefined;
    saveGate = new Promise<void>((resolve) => { release = resolve; });
    const saver = createSaver();
    type(saver, "one");
    await vi.advanceTimersByTimeAsync(600);
    expect(saves).toEqual(["one"]);
    type(saver, "one two");
    await vi.advanceTimersByTimeAsync(600);
    expect(saves).toEqual(["one"]); // still waiting for the first save
    saveGate = undefined;
    release();
    await vi.advanceTimersByTimeAsync(10);
    await vi.advanceTimersByTimeAsync(600);
    expect(saves).toEqual(["one", "one two"]);
    expect(saver.status).toBe("saved");
  });

  it("a failed save keeps the text locally, retries with backoff and recovers", async () => {
    outcomes = [new Error("offline"), new Error("offline")];
    const saver = createSaver();
    type(saver, "select 2");
    await vi.advanceTimersByTimeAsync(600);
    expect(saver.status).toBe("failed");
    expect(fallbacks.at(-1)).toBe("select 2");
    await vi.advanceTimersByTimeAsync(1000); // first retry fails too
    expect(saves.length).toBe(2);
    expect(saver.status).toBe("failed");
    await vi.advanceTimersByTimeAsync(1850); // t = 3450: the second retry is due at 3500
    expect(saves.length).toBe(2); // second delay is 2000 ms
    await vi.advanceTimersByTimeAsync(100);
    expect(saves.length).toBe(3);
    expect(saver.status).toBe("saved");
    expect(fallbacks.at(-1)).toBeNull();
  });

  it("flush retries a failed save at once and reports the result", async () => {
    outcomes = [new Error("offline")];
    const saver = createSaver();
    type(saver, "x");
    await vi.advanceTimersByTimeAsync(600);
    expect(saver.status).toBe("failed");
    expect(await saver.flush()).toBe(true);
    expect(saves).toEqual(["x", "x"]);
    outcomes = [new Error("still offline")];
    type(saver, "xy");
    expect(await saver.flush()).toBe(false);
    saver.dispose();
  });

  it("a conflict stops saving until the user decides", async () => {
    outcomes = ["conflict"];
    const saver = createSaver();
    type(saver, "mine");
    await vi.advanceTimersByTimeAsync(600);
    expect(saver.status).toBe("conflict");
    type(saver, "mine more");
    await vi.advanceTimersByTimeAsync(5000);
    expect(saves).toEqual(["mine"]);
    expect(await saver.flush()).toBe(false);
    saver.resumeAfterConflict();
    await vi.advanceTimersByTimeAsync(10);
    expect(saves).toEqual(["mine", "mine more"]);
    expect(saver.status).toBe("saved");
  });

  it("markClean (reload from disk) drops pending work", async () => {
    outcomes = ["conflict"];
    const saver = createSaver();
    type(saver, "mine");
    await vi.advanceTimersByTimeAsync(600);
    type(saver, "disk text");
    saver.markClean();
    await vi.advanceTimersByTimeAsync(5000);
    expect(saves).toEqual(["mine"]);
    expect(saver.status).toBe("saved");
    expect(saver.hasUnsavedChanges).toBe(false);
  });

  it("persistFallbackNow keeps unsaved text for a quit and does nothing when saved", async () => {
    const saver = createSaver();
    saver.persistFallbackNow();
    expect(fallbacks).toEqual([]);
    type(saver, "typing");
    saver.persistFallbackNow();
    expect(fallbacks).toEqual(["typing"]);
    saver.dispose();
  });
});
