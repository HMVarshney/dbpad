import { signal } from "@preact/signals";
import type { FailurePolicy } from "./batchRun";

const STORAGE_KEY = "dbpad.run";

export const MIN_PARALLEL_LIMIT = 2;
export const MAX_PARALLEL_LIMIT = 8;

export interface RunSettings {
  execution: "sequential" | "parallel";
  parallelLimit: number;
  onFailure: FailurePolicy;
  /** Open the run report at the end of every batch (off: only when something did not succeed). */
  showReport: boolean;
}

export const DEFAULT_RUN_SETTINGS: RunSettings = {
  execution: "sequential", parallelLimit: 4, onFailure: "stop", showReport: true,
};

/** Every field is checked on its own; anything unexpected falls back to the default. */
export function parseRunSettings(rawText: string | null): RunSettings {
  let persisted: Partial<Record<keyof RunSettings, unknown>> = {};
  try {
    const parsed: unknown = rawText ? JSON.parse(rawText) : null;
    if (parsed && typeof parsed === "object") persisted = parsed;
  } catch {
    /* unreadable: defaults */
  }
  const parallelLimit = persisted.parallelLimit;
  return {
    execution: persisted.execution === "parallel" ? "parallel" : DEFAULT_RUN_SETTINGS.execution,
    parallelLimit: typeof parallelLimit === "number" && Number.isInteger(parallelLimit)
      && parallelLimit >= MIN_PARALLEL_LIMIT && parallelLimit <= MAX_PARALLEL_LIMIT
      ? parallelLimit : DEFAULT_RUN_SETTINGS.parallelLimit,
    onFailure: persisted.onFailure === "skip" ? "skip" : DEFAULT_RUN_SETTINGS.onFailure,
    showReport: persisted.showReport === false ? false : DEFAULT_RUN_SETTINGS.showReport,
  };
}

function loadSettings(): RunSettings {
  try {
    return parseRunSettings(localStorage.getItem(STORAGE_KEY));
  } catch {
    return DEFAULT_RUN_SETTINGS;
  }
}

export const runSettings = signal<RunSettings>(loadSettings());

export function updateRunSettings(changes: Partial<RunSettings>): void {
  runSettings.value = { ...runSettings.peek(), ...changes };
  localStorage.setItem(STORAGE_KEY, JSON.stringify(runSettings.peek()));
}
