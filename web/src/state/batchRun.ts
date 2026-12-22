/**
 * The scheduler of a batch run: pure (no api, store or signals). Statements start in order on a fixed set of worker
 * lanes, never more than `concurrency` at once, and the returned promise always settles.
 */

export type StatementStatus = "queued" | "running" | "done" | "failed" | "cancelled" | "notRun";
export type FailurePolicy = "stop" | "skip";

export interface StatementOutcome {
  status: "done" | "failed" | "cancelled";
  message?: string;
  /** The connection dropped: transaction, SET values and temporary tables are gone. */
  sessionReset?: boolean;
  /** The session is still inside a transaction after the statement (Postgres: an aborted one after a failure). */
  leftTransactionOpen?: boolean;
}

/** Resolves with the function that gives the slot back, or null when `abortSignal` fired while waiting. */
export type AcquireSlot = (abortSignal: AbortSignal) => Promise<(() => void) | null>;

export interface BatchOptions<BatchStatement> {
  statements: readonly BatchStatement[];
  concurrency: number;
  onFailure: FailurePolicy;
  execute: (statement: BatchStatement, workerIndex: number, statementIndex: number) => Promise<StatementOutcome>;
  /** Called once when the user cancels, to stop what is running. */
  cancelInFlight?: () => void;
  /** A shared limit on top of `concurrency`; a statement waiting for it stays queued. */
  acquireSlot?: AcquireSlot;
  onStart?: (statementIndex: number) => void;
  onSettle?: (statementIndex: number, outcome: StatementOutcome) => void;
}

export interface BatchEnd {
  statuses: StatementStatus[];
  /** Why statements were left out; null when everything was started. */
  stopReason: string | null;
  cancelled: boolean;
}

export interface BatchHandle {
  finished: Promise<BatchEnd>;
  cancel: () => void;
}

export function startBatch<BatchStatement>(options: BatchOptions<BatchStatement>): BatchHandle {
  const { statements, concurrency, onFailure, execute, cancelInFlight, acquireSlot, onStart, onSettle } = options;
  const statuses: StatementStatus[] = statements.map(() => "queued");
  // aborted when nothing more may start (stop, cancel, or everything already started): releases waiting lanes
  const noMoreStarts = new AbortController();
  let nextStatementIndex = 0;
  let stopReason: string | null = null;
  let cancelled = false;
  let isFinished = false;

  const stopStarting = (reason: string) => {
    if (noMoreStarts.signal.aborted) return;
    stopReason = reason;
    noMoreStarts.abort();
  };

  const applyFailurePolicy = (statementIndex: number, outcome: StatementOutcome) => {
    if (outcome.status === "done" || nextStatementIndex >= statements.length) return;
    const number = statementIndex + 1;
    const isSequential = concurrency === 1;
    if (isSequential && outcome.sessionReset) {
      stopStarting(`Stopped at statement #${number}: the session was reset, so later statements would run outside the lost transaction and SET values.`);
    } else if (isSequential && outcome.leftTransactionOpen) {
      stopStarting(`Stopped at statement #${number}: the transaction is still open after the failure (a later COMMIT could silently roll back). Run ROLLBACK to end it.`);
    } else if (onFailure === "stop") {
      stopStarting(`Stopped after statement #${number} ${outcome.status === "cancelled" ? "was cancelled" : "failed"}.`);
    }
  };

  const runLane = async (workerIndex: number) => {
    while (!noMoreStarts.signal.aborted && nextStatementIndex < statements.length) {
      const releaseSlot = acquireSlot ? await acquireSlot(noMoreStarts.signal) : () => undefined;
      if (!releaseSlot) return;
      try {
        if (noMoreStarts.signal.aborted || nextStatementIndex >= statements.length) return;
        const statementIndex = nextStatementIndex;
        nextStatementIndex += 1;
        statuses[statementIndex] = "running";
        onStart?.(statementIndex);
        let outcome: StatementOutcome;
        try {
          outcome = await execute(statements[statementIndex], workerIndex, statementIndex);
        } catch (executeError) {
          outcome = { status: "failed", message: executeError instanceof Error ? executeError.message : String(executeError) };
        }
        statuses[statementIndex] = outcome.status;
        onSettle?.(statementIndex, outcome);
        if (!cancelled) applyFailurePolicy(statementIndex, outcome);
        // the last statement was taken: lanes still waiting for a slot have nothing to do
        if (nextStatementIndex >= statements.length) noMoreStarts.abort();
      } finally {
        releaseSlot();
      }
    }
  };

  const laneCount = Math.max(1, Math.min(concurrency, statements.length));
  const finished = Promise.allSettled(Array.from({ length: laneCount }, (_unused, workerIndex) => runLane(workerIndex)))
    .then((): BatchEnd => {
      isFinished = true;
      statuses.forEach((status, statementIndex) => {
        if (status === "queued" || status === "running") statuses[statementIndex] = "notRun";
      });
      return { statuses, stopReason, cancelled };
    });

  const cancel = () => {
    if (isFinished || cancelled) return;
    cancelled = true;
    stopReason = "Cancelled by you.";
    noMoreStarts.abort();
    cancelInFlight?.();
  };
  return { finished, cancel };
}

/** A counting semaphore with a first-in, first-out queue. */
export function createSlotLimiter(limit: number): AcquireSlot {
  let slotsInUse = 0;
  const waiting: (() => void)[] = [];

  const releaseOnce = () => {
    let released = false;
    return () => {
      if (released) return;
      released = true;
      const nextWaiter = waiting.shift();
      if (nextWaiter) nextWaiter();
      else slotsInUse -= 1;
    };
  };

  return (abortSignal) => new Promise((resolve) => {
    if (abortSignal.aborted) { resolve(null); return; }
    if (slotsInUse < limit) {
      slotsInUse += 1;
      resolve(releaseOnce());
      return;
    }
    const grant = () => {
      abortSignal.removeEventListener("abort", giveUp);
      resolve(releaseOnce());
    };
    const giveUp = () => {
      waiting.splice(waiting.indexOf(grant), 1);
      resolve(null);
    };
    waiting.push(grant);
    abortSignal.addEventListener("abort", giveUp, { once: true });
  });
}
