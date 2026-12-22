import { describe, expect, it } from "vitest";
import { createSlotLimiter, startBatch, type BatchOptions, type StatementOutcome } from "./batchRun";

const numbers = (count: number) => Array.from({ length: count }, (_unused, index) => index + 1);
const tick = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

/** An executor whose statements finish only when the test says so. */
function controlledExecutor() {
  const pending = new Map<number, (outcome: StatementOutcome) => void>();
  const started: number[] = [];
  let maxInFlight = 0;
  return {
    started,
    pending,
    maxInFlight: () => maxInFlight,
    execute: (statement: number) => new Promise<StatementOutcome>((resolve) => {
      started.push(statement);
      pending.set(statement, (outcome) => { pending.delete(statement); resolve(outcome); });
      maxInFlight = Math.max(maxInFlight, pending.size);
    }),
    finish: async (statement: number, outcome: StatementOutcome = { status: "done" }) => {
      pending.get(statement)!(outcome);
      await tick();
    },
  };
}

function run(options: Partial<BatchOptions<number>> & Pick<BatchOptions<number>, "execute">) {
  return startBatch<number>({ statements: numbers(6), concurrency: 1, onFailure: "stop", ...options });
}

const failing = (failures: Record<number, StatementOutcome>) => async (statement: number): Promise<StatementOutcome> => (
  failures[statement] ?? { status: "done" }
);

describe("startBatch", () => {
  it("runs one at a time in order", async () => {
    const events: string[] = [];
    const end = await run({
      execute: async (statement) => { events.push(`start ${statement}`); await tick(); events.push(`end ${statement}`); return { status: "done" }; },
    }).finished;
    expect(events).toEqual(numbers(6).flatMap((statement) => [`start ${statement}`, `end ${statement}`]));
    expect(end).toEqual({ statuses: Array(6).fill("done"), stopReason: null, cancelled: false });
  });

  it("never exceeds the limit, starts in order and uses that many lanes", async () => {
    const executor = controlledExecutor();
    const workerIndexes = new Set<number>();
    const batch = run({
      statements: numbers(10), concurrency: 4,
      execute: (statement, workerIndex) => { workerIndexes.add(workerIndex); return executor.execute(statement); },
    });
    await tick();
    expect(executor.started).toEqual([1, 2, 3, 4]);
    await executor.finish(3);
    expect(executor.started).toEqual([1, 2, 3, 4, 5]);
    while (executor.pending.size > 0) await executor.finish([...executor.pending.keys()][0]);
    await batch.finished;
    expect(executor.started).toEqual(numbers(10));
    expect(executor.maxInFlight()).toBe(4);
    expect([...workerIndexes].sort()).toEqual([0, 1, 2, 3]);
  });

  it("stop: starts nothing new after a failure and lets in-flight ones finish", async () => {
    const executor = controlledExecutor();
    let cancelCalls = 0;
    const batch = run({ concurrency: 3, execute: executor.execute, cancelInFlight: () => { cancelCalls += 1; } });
    await tick();
    await executor.finish(2, { status: "failed" });
    await executor.finish(1);
    await executor.finish(3);
    const end = await batch.finished;
    expect(executor.started).toEqual([1, 2, 3]);
    expect(end.statuses).toEqual(["done", "failed", "done", "notRun", "notRun", "notRun"]);
    expect(end.stopReason).toBe("Stopped after statement #2 failed.");
    expect(cancelCalls).toBe(0);
  });

  it("skip: carries on", async () => {
    const end = await run({ onFailure: "skip", execute: failing({ 2: { status: "failed" }, 4: { status: "cancelled" } }) }).finished;
    expect(end.statuses).toEqual(["done", "failed", "done", "cancelled", "done", "done"]);
    expect(end.stopReason).toBeNull();
  });

  it("has no stop reason when the last statement fails", async () => {
    const end = await run({ execute: failing({ 6: { status: "failed" } }) }).finished;
    expect(end.stopReason).toBeNull();
  });

  it.each(["stop", "skip"] as const)("sequential %s stops on an aborted transaction", async (onFailure) => {
    const end = await run({ onFailure, execute: failing({ 3: { status: "failed", leftTransactionOpen: true } }) }).finished;
    expect(end.statuses).toEqual(["done", "done", "failed", "notRun", "notRun", "notRun"]);
    expect(end.stopReason).toContain("transaction is still open");
  });

  it.each(["stop", "skip"] as const)("sequential %s stops on a session reset", async (onFailure) => {
    const end = await run({ onFailure, execute: failing({ 1: { status: "failed", sessionReset: true } }) }).finished;
    expect(end.statuses.slice(1)).toEqual(Array(5).fill("notRun"));
    expect(end.stopReason).toContain("session was reset");
  });

  it("parallel skip treats a session reset as a failed statement", async () => {
    const end = await run({ concurrency: 2, onFailure: "skip", execute: failing({ 1: { status: "failed", sessionReset: true } }) }).finished;
    expect(end.statuses).toEqual(["failed", "done", "done", "done", "done", "done"]);
  });

  it("cancel: cancels what is in flight, the rest is not run", async () => {
    const executor = controlledExecutor();
    let cancelCalls = 0;
    const batch = run({ concurrency: 2, onFailure: "skip", execute: executor.execute, cancelInFlight: () => { cancelCalls += 1; } });
    await tick();
    batch.cancel();
    batch.cancel();
    await executor.finish(1, { status: "cancelled" });
    await executor.finish(2);
    const end = await batch.finished;
    expect(cancelCalls).toBe(1);
    expect(end.statuses).toEqual(["cancelled", "done", "notRun", "notRun", "notRun", "notRun"]);
    expect(end).toMatchObject({ cancelled: true, stopReason: "Cancelled by you." });
  });

  it("an executor that throws counts as failed and the batch settles", async () => {
    const messages: (string | undefined)[] = [];
    const end = await run({
      onFailure: "skip",
      execute: async (statement) => { if (statement === 2) throw new Error("boom"); return { status: "done" }; },
      onSettle: (_statementIndex, outcome) => messages.push(outcome.message),
    }).finished;
    expect(end.statuses).toEqual(["done", "failed", "done", "done", "done", "done"]);
    expect(messages[1]).toBe("boom");
  });

  it("runs 500 statements", async () => {
    const end = await run({
      statements: numbers(500), concurrency: 8, onFailure: "skip",
      execute: failing({ 250: { status: "failed" } }),
    }).finished;
    expect(end.statuses.filter((status) => status === "done")).toHaveLength(499);
    expect(end.statuses[249]).toBe("failed");
  });
});

describe("shared slot limit", () => {
  it("caps two batches together and keeps waiting statements queued", async () => {
    const acquireSlot = createSlotLimiter(8);
    const executor = controlledExecutor();
    const startedIndexes: number[] = [];
    const first = run({ statements: numbers(6), concurrency: 6, execute: executor.execute, acquireSlot });
    const second = run({
      statements: numbers(6).map((statement) => statement + 100), concurrency: 6, execute: executor.execute, acquireSlot,
      onStart: (statementIndex) => startedIndexes.push(statementIndex),
    });
    await tick();
    expect(executor.pending.size).toBe(8);
    expect(startedIndexes).toEqual([0, 1]);
    while (executor.pending.size > 0) await executor.finish([...executor.pending.keys()][0]);
    await Promise.all([first.finished, second.finished]);
    expect(executor.maxInFlight()).toBe(8);
    expect(executor.started).toHaveLength(12);
  });

  it.each(["cancel", "failure"])("releases waiting lanes on %s", async (stopCause) => {
    const acquireSlot = createSlotLimiter(1);
    const executor = controlledExecutor();
    const holder = run({ statements: [1], execute: executor.execute, acquireSlot });
    const waiting = run({ statements: [11, 12], concurrency: 2, execute: executor.execute, acquireSlot });
    await tick();
    expect(executor.started).toEqual([1]);
    if (stopCause === "cancel") {
      waiting.cancel();
      expect((await waiting.finished).statuses).toEqual(["notRun", "notRun"]);
      await executor.finish(1);
    } else {
      await executor.finish(1);
      await executor.finish(11, { status: "failed" });
      expect((await waiting.finished).statuses).toEqual(["failed", "notRun"]);
    }
    await holder.finished;
    // every slot came back
    const releaseSlot = await acquireSlot(new AbortController().signal);
    expect(releaseSlot).not.toBeNull();
  });
});
