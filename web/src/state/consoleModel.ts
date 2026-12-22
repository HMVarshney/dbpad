import type { PersistedTab } from "./tabModel";

/** Longest console name the server accepts (characters). */
export const MAX_CONSOLE_NAME_LENGTH = 100;

/** A console whose text is whitespace only counts as empty: closing it deletes it. */
export function isBlankConsoleText(text: string): boolean {
  return text.trim() === "";
}

/** Mirrors the server's rename rules (`internal/consoles.ValidateName`) so the UI can reject a name inline; "" = valid. */
export function consoleNameProblem(rawName: string): string {
  const name = rawName.trim().replace(/\.sql$/i, "");
  if (name === "") return "Name must not be empty";
  if ([...name].length > MAX_CONSOLE_NAME_LENGTH) return `Name must be at most ${MAX_CONSOLE_NAME_LENGTH} characters`;
  if (name.startsWith(".")) return "Name must not start with a dot";
  if (/[/\\]/.test(name)) return "Name must not contain / or \\";
  if (name.includes("..")) return "Name must not contain ..";
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f-\u009f]/.test(name)) return "Name must not contain control characters";
  return "";
}

const DDL_TITLE_SUFFIX = " DDL";

/** `<table> DDL` tabs are never saved: they can be regenerated. */
export function isDdlTitle(title: string): boolean {
  return title.endsWith(DDL_TITLE_SUFFIX);
}

/** A saved console's tab title is its name; an unsaved (DDL) tab keeps its own title. */
export function consoleTabTitle(consoleName: string | undefined, fallbackTitle: string): string {
  return consoleName ?? fallbackTitle;
}

export interface MigrationPlan {
  /** Empty old console tabs: removed without creating a file. */
  dropTabIds: string[];
  /** Non-empty old console tabs, in tab order: each becomes a console file. */
  convertTabIds: string[];
}

/**
 * First-run migration of console tabs persisted before consoles were saved (their SQL lives in localStorage):
 * empty ones are dropped, non-empty ones become console files. Table tabs, DDL tabs and tabs that already
 * have a console are left alone.
 */
export function planConsoleMigration(
  persistedTabs: readonly PersistedTab[], readSql: (tabId: string) => string,
): MigrationPlan {
  const plan: MigrationPlan = { dropTabIds: [], convertTabIds: [] };
  for (const persistedTab of persistedTabs) {
    if (persistedTab.kind === "table" || persistedTab.kind === "redisKey" || persistedTab.consoleId !== undefined || isDdlTitle(persistedTab.title)) continue;
    if (isBlankConsoleText(readSql(persistedTab.id))) plan.dropTabIds.push(persistedTab.id);
    else plan.convertTabIds.push(persistedTab.id);
  }
  return plan;
}

// ---------- autosave state machine ----------

export type SaveStatus = "saved" | "saving" | "failed" | "conflict";
export type SaveOutcome = "saved" | "conflict";

export interface AutosaverDeps {
  /** The current text (read when a save starts, so typing never builds strings). */
  readText: () => string;
  /** Sends the text; resolves "conflict" when the file changed on disk, rejects on any other failure. */
  save: (text: string) => Promise<SaveOutcome>;
  /** Keeps (text) or clears (null) the local fallback copy that survives a failed save or a quit. */
  persistFallback: (text: string | null) => void;
  onStatus: (status: SaveStatus) => void;
  debounceMs?: number;
  /** Delay before each retry of a failed save; the last value repeats. */
  retryDelaysMs?: readonly number[];
}

export const AUTOSAVE_DEBOUNCE_MS = 500;
export const AUTOSAVE_RETRY_DELAYS_MS: readonly number[] = [1000, 2000, 4000, 8000, 15000, 30000];

/**
 * Debounced autosave of one console. `touch()` after every edit; the save starts `debounceMs` after the last edit,
 * never blocks typing, retries failures with backoff (keeping the text in the fallback copy) and stops on a conflict
 * until the user decides. `flush()` saves right now (tab switch, close, blur).
 */
export class Autosaver {
  private revision = 0;
  private savedRevision = 0;
  private statusValue: SaveStatus = "saved";
  private debounceTimer: ReturnType<typeof setTimeout> | undefined;
  private retryTimer: ReturnType<typeof setTimeout> | undefined;
  private inFlight: Promise<void> | undefined;
  private failureCount = 0;
  private disposed = false;
  private readonly debounceMs: number;
  private readonly retryDelaysMs: readonly number[];

  constructor(private readonly deps: AutosaverDeps) {
    this.debounceMs = deps.debounceMs ?? AUTOSAVE_DEBOUNCE_MS;
    this.retryDelaysMs = deps.retryDelaysMs ?? AUTOSAVE_RETRY_DELAYS_MS;
  }

  get status(): SaveStatus { return this.statusValue; }
  get hasUnsavedChanges(): boolean { return this.revision !== this.savedRevision; }

  private setStatus(status: SaveStatus): void {
    if (this.statusValue === status) return;
    this.statusValue = status;
    this.deps.onStatus(status);
  }

  private clearTimers(): void {
    clearTimeout(this.debounceTimer);
    clearTimeout(this.retryTimer);
    this.debounceTimer = undefined;
    this.retryTimer = undefined;
  }

  /** The text changed. */
  touch(): void {
    if (this.disposed) return;
    this.revision += 1;
    if (this.statusValue === "conflict") return; // text keeps changing; nothing is sent until the user decides
    clearTimeout(this.retryTimer);
    this.retryTimer = undefined;
    this.setStatus("saving");
    clearTimeout(this.debounceTimer);
    this.debounceTimer = setTimeout(() => { this.debounceTimer = undefined; void this.run(); }, this.debounceMs);
  }

  private async run(): Promise<void> {
    if (this.disposed || this.inFlight || this.statusValue === "conflict") return;
    const startedRevision = this.revision;
    const text = this.deps.readText();
    this.setStatus("saving");
    this.inFlight = (async () => {
      try {
        const outcome = await this.deps.save(text);
        if (outcome === "conflict") {
          this.setStatus("conflict");
          this.deps.persistFallback(this.deps.readText());
          return;
        }
        this.failureCount = 0;
        this.savedRevision = Math.max(this.savedRevision, startedRevision);
        if (this.revision !== startedRevision) {
          if (this.debounceTimer === undefined) this.debounceTimer = setTimeout(() => { this.debounceTimer = undefined; void this.run(); }, 0);
          return;
        }
        this.deps.persistFallback(null);
        this.setStatus("saved");
      } catch {
        this.deps.persistFallback(this.deps.readText());
        this.setStatus("failed");
        const delay = this.retryDelaysMs[Math.min(this.failureCount, this.retryDelaysMs.length - 1)] ?? 1000;
        this.failureCount += 1;
        clearTimeout(this.retryTimer);
        this.retryTimer = setTimeout(() => { this.retryTimer = undefined; void this.run(); }, delay);
      }
    })();
    try { await this.inFlight; } finally { this.inFlight = undefined; }
  }

  /** Saves any unsaved text now. Resolves true when everything is saved (a conflict or failure resolves false). */
  async flush(): Promise<boolean> {
    if (this.disposed) return true;
    this.clearTimers();
    while (this.inFlight) await this.inFlight;
    if (this.statusValue === "conflict") return false;
    if (this.hasUnsavedChanges || this.statusValue === "failed") {
      await this.run();
      while (this.inFlight) await this.inFlight;
      // an edit that arrived while saving is covered by one more round
      if (this.statusValue === "saved" && this.hasUnsavedChanges) await this.flush();
    }
    return this.statusValue === "saved";
  }

  /** Synchronous: keeps the unsaved text in the fallback copy (before unload, where nothing can be awaited). */
  persistFallbackNow(): void {
    if (this.hasUnsavedChanges || this.statusValue === "failed" || this.statusValue === "conflict") {
      this.deps.persistFallback(this.deps.readText());
    }
  }

  /** "Keep mine" after a conflict: the current text is sent on top of the disk version. */
  resumeAfterConflict(): void {
    if (this.statusValue !== "conflict") return;
    this.statusValue = "saving";
    this.deps.onStatus("saving");
    this.revision += 1;
    clearTimeout(this.debounceTimer);
    this.debounceTimer = setTimeout(() => { this.debounceTimer = undefined; void this.run(); }, 0);
  }

  /** The editor text was replaced by what is on disk ("Reload from disk"): nothing is pending any more. */
  markClean(): void {
    this.clearTimers();
    this.savedRevision = this.revision;
    this.failureCount = 0;
    this.deps.persistFallback(null);
    this.setStatus("saved");
  }

  dispose(): void {
    this.disposed = true;
    this.clearTimers();
  }
}
