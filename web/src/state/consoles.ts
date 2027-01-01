import { signal } from "@preact/signals";
import {
  conflictOf, createConsole, deleteConsole, fetchConsole, listConsoles, saveConsoleText, updateConsole, closeSession,
} from "../api";
import type { Loadable } from "../components/explorer/flatten";
import type { ConsoleConflict, ConsoleDocument, ConsoleInfo, Profile } from "../types";
import {
  Autosaver, consoleNameProblem, isBlankConsoleText, planConsoleMigration, type SaveOutcome, type SaveStatus,
} from "./consoleModel";
import { alertDialog, confirmDialog } from "./dialogs";
import { editorViewFor } from "./editorRegistry";
import {
  activeTabId, editorTabs, openConsoleTab, persistTabs, removeTab, setTabTitle, tabRemovedListeners,
  type EditorTab,
} from "./store";

const FALLBACK_STORAGE_PREFIX = "dbpad.unsaved.";
const MIGRATION_DONE_STORAGE_KEY = "dbpad.consolesMigrated";
const OLD_SQL_STORAGE_PREFIX = "dbpad.sql.";

// ---------- reactive state (keyed by editor tab id) ----------

/** The save state shown in the console's toolbar. */
export const consoleSaveStatuses = signal<Readonly<Record<string, SaveStatus>>>({});
/** Restored console tabs whose text is still being loaded from the server (or failed to load). */
export const consoleLoadStates = signal<Readonly<Record<string, "loading" | "error">>>({});

function setRecord<Value>(record: { value: Readonly<Record<string, Value>> }, tabId: string, value: Value | undefined): void {
  const next = { ...record.value };
  if (value === undefined) delete next[tabId];
  else next[tabId] = value;
  record.value = next;
}

// ---------- per-tab sessions ----------

interface ConsoleSession {
  saver: Autosaver;
  consoleId: string;
  /** The file's modification time after our last save/load; sent so the server can detect outside edits. */
  baseModifiedAt: string | undefined;
  conflict: ConsoleConflict | undefined;
  promptOpen: boolean;
}

const sessions = new Map<string, ConsoleSession>();

function readFallback(consoleId: string): string | null {
  try { return localStorage.getItem(FALLBACK_STORAGE_PREFIX + consoleId); } catch { return null; }
}

function writeFallback(consoleId: string, text: string | null): void {
  try {
    if (text === null) localStorage.removeItem(FALLBACK_STORAGE_PREFIX + consoleId);
    else localStorage.setItem(FALLBACK_STORAGE_PREFIX + consoleId, text);
  } catch { /* storage full or denied: the server copy is the only one */ }
}

/** The tab's current text: the live editor if mounted, else the last known text. */
export function currentConsoleText(editorTab: EditorTab): string {
  return editorViewFor(editorTab.id)?.state.doc.toString() ?? editorTab.sql;
}

function attachConsole(editorTab: EditorTab, consoleInfo: ConsoleInfo): ConsoleSession {
  const consoleId = consoleInfo.id;
  const session: ConsoleSession = {
    consoleId, baseModifiedAt: consoleInfo.modifiedAt, conflict: undefined, promptOpen: false,
    saver: new Autosaver({
      readText: () => currentConsoleText(editorTab),
      save: async (text): Promise<SaveOutcome> => {
        try {
          const saved = await saveConsoleText(consoleId, text, session.baseModifiedAt);
          session.baseModifiedAt = saved.modifiedAt;
          return "saved";
        } catch (requestError) {
          const conflict = conflictOf(requestError);
          if (!conflict) throw requestError;
          session.conflict = conflict;
          return "conflict";
        }
      },
      persistFallback: (text) => writeFallback(consoleId, text),
      onStatus: (status) => {
        setRecord(consoleSaveStatuses, editorTab.id, status);
        if (status === "conflict") void resolveConflict(editorTab);
        if (status === "saved") invalidateConsoleList(editorTab.profileId);
      },
    }),
  };
  sessions.set(editorTab.id, session);
  setRecord(consoleSaveStatuses, editorTab.id, "saved");
  return session;
}

tabRemovedListeners.push((tabId) => {
  sessions.get(tabId)?.saver.dispose();
  sessions.delete(tabId);
  setRecord(consoleSaveStatuses, tabId, undefined);
  setRecord(consoleLoadStates, tabId, undefined);
});

/** The editor text changed: schedule an autosave (never blocks typing). */
export function consoleTextChanged(editorTab: EditorTab): void {
  sessions.get(editorTab.id)?.saver.touch();
}

/** "Not saved — retry": saves right now. */
export async function retryConsoleSave(editorTab: EditorTab): Promise<void> {
  await sessions.get(editorTab.id)?.saver.flush();
}

export async function flushConsole(tabId: string): Promise<boolean> {
  return (await sessions.get(tabId)?.saver.flush()) ?? true;
}

export async function flushAllConsoles(): Promise<void> {
  await Promise.all([...sessions.values()].map((session) => session.saver.flush()));
}

/** Asks what to do when the file changed on disk since the last save: reload it or keep the editor's text. */
export async function resolveConflict(editorTab: EditorTab): Promise<void> {
  const session = sessions.get(editorTab.id);
  if (!session?.conflict || session.promptOpen) return;
  session.promptOpen = true;
  const reloadFromDisk = await confirmDialog({
    title: `"${editorTab.title}" changed on disk`,
    message: "The console file was edited outside dbpad since it was last saved. Reloading takes the version on disk and replaces the text in the editor; keeping yours overwrites the file.",
    confirmLabel: "Reload from disk",
    cancelLabel: "Keep mine",
    destructive: true,
  });
  session.promptOpen = false;
  const conflict = session.conflict;
  if (!conflict || sessions.get(editorTab.id) !== session) return;
  session.conflict = undefined;
  session.baseModifiedAt = conflict.modifiedAt;
  if (reloadFromDisk) {
    editorTab.sql = conflict.text;
    const editorView = editorViewFor(editorTab.id);
    editorView?.dispatch({ changes: { from: 0, to: editorView.state.doc.length, insert: conflict.text } });
    session.saver.markClean();
  } else {
    session.saver.resumeAfterConflict();
  }
}

// ---------- console list per connection (local files; fetched when the Consoles group opens) ----------

export const consoleLists = signal<ReadonlyMap<string, Loadable<ConsoleInfo[]>>>(new Map());

function setConsoleList(profileId: string, state: Loadable<ConsoleInfo[]>): void {
  const next = new Map(consoleLists.peek());
  next.set(profileId, state);
  consoleLists.value = next;
}

/** (Re)reads the connection's console files; the previous list stays visible while loading. */
export async function loadConsoleList(profileId: string): Promise<void> {
  if (consoleLists.peek().get(profileId)?.status !== "loaded") setConsoleList(profileId, { status: "loading" });
  try {
    setConsoleList(profileId, { status: "loaded", value: await listConsoles(profileId) });
  } catch (requestError) {
    setConsoleList(profileId, { status: "error", message: requestError instanceof Error ? requestError.message : String(requestError) });
  }
}

/** Re-reads the list after a change, but only if it was ever shown (the files are local, so this is cheap). */
export function invalidateConsoleList(profileId: string): void {
  if (consoleLists.peek().has(profileId)) void loadConsoleList(profileId);
}

export function forgetConsoleList(profileId: string): void {
  const next = new Map(consoleLists.peek());
  next.delete(profileId);
  consoleLists.value = next;
}

// ---------- opening, creating ----------

function reportFailure(title: string, requestError: unknown): Promise<void> {
  return alertDialog({ title, message: requestError instanceof Error ? requestError.message : String(requestError) });
}

/** The text to show: a locally kept unsaved copy (failed save, quit mid-edit) wins over the file; it is saved again. */
function openDocument(profile: Profile, consoleDocument: ConsoleDocument, databaseOverride?: string): EditorTab {
  const fallbackText = readFallback(consoleDocument.id);
  const textToShow = fallbackText !== null && fallbackText !== consoleDocument.text ? fallbackText : consoleDocument.text;
  const editorTab = openConsoleTab(profile, {
    id: consoleDocument.id, name: consoleDocument.name, database: databaseOverride ?? consoleDocument.database, text: textToShow,
  });
  if (!sessions.has(editorTab.id)) {
    const session = attachConsole(editorTab, consoleDocument);
    if (textToShow !== consoleDocument.text) session.saver.touch();
    else writeFallback(consoleDocument.id, null);
  }
  return editorTab;
}

/** Saves the first text of a console just created; a console that cannot take it is removed again. */
async function writeInitialText(created: ConsoleDocument, initialText: string): Promise<ConsoleDocument> {
  try {
    const saved = await saveConsoleText(created.id, initialText, created.modifiedAt);
    // the new modification time, or the first autosave would report an outside change
    return { ...created, text: initialText, modifiedAt: saved.modifiedAt };
  } catch (requestError) {
    await deleteConsole(created.id).catch(() => undefined);
    throw requestError;
  }
}

/** Creates the next numbered console file for the connection and opens it. */
export async function startNewConsole(
  profile: Profile, database?: string, initialText?: string,
): Promise<EditorTab | undefined> {
  try {
    let created = await createConsole(profile.id, database ?? profile.database);
    if (initialText) created = await writeInitialText(created, initialText);
    const editorTab = openDocument(profile, created);
    invalidateConsoleList(profile.id);
    return editorTab;
  } catch (requestError) {
    await reportFailure("Could not create console", requestError);
    return undefined;
  }
}

/** Opens a saved console in a tab, or focuses its tab if it is already open. */
export async function openSavedConsole(profile: Profile, consoleInfo: ConsoleInfo, databaseOverride?: string): Promise<EditorTab | undefined> {
  const openTabForConsole = editorTabs.peek().find((editorTab) => editorTab.consoleId === consoleInfo.id);
  if (openTabForConsole) {
    activeTabId.value = openTabForConsole.id;
    persistTabs();
    return openTabForConsole;
  }
  try {
    const consoleDocument = await fetchConsole(consoleInfo.id);
    const editorTab = openDocument(profile, consoleDocument, databaseOverride);
    invalidateConsoleList(profile.id);
    return editorTab;
  } catch (requestError) {
    await reportFailure("Could not open console", requestError);
    invalidateConsoleList(profile.id);
    return undefined;
  }
}

/** Remembers the database picked in the console's toolbar. */
export function saveConsoleDatabase(editorTab: EditorTab): void {
  if (!editorTab.consoleId) return;
  void updateConsole(editorTab.consoleId, { database: editorTab.database }).catch(() => undefined);
}

// ---------- closing, renaming, deleting ----------

/**
 * Called when a console tab is about to close (after the usual running/pending/transaction prompts).
 * A whitespace-only console is deleted; any other text is saved first and the file stays.
 * Returns false when the user chose to keep the tab open.
 */
export async function finishConsoleOnClose(editorTab: EditorTab): Promise<boolean> {
  if (!editorTab.consoleId) return true; // `<table> DDL` tabs are discarded
  const session = sessions.get(editorTab.id);
  if (!session) return true; // text never loaded (the console file is untouched)
  if (isBlankConsoleText(currentConsoleText(editorTab))) {
    session.saver.dispose();
    writeFallback(session.consoleId, null);
    await deleteConsole(session.consoleId).catch(() => undefined);
    invalidateConsoleList(editorTab.profileId);
    return true;
  }
  const saved = await session.saver.flush();
  if (!saved) {
    const closeAnyway = await confirmDialog({
      title: `Could not save "${editorTab.title}"`,
      message: session.conflict || session.saver.status === "conflict"
        ? "The file was changed outside dbpad. Closing keeps the version on disk."
        : "The console could not be saved. Closing keeps your text in this app's local cache; it comes back when you reopen the console.",
      confirmLabel: "Close anyway",
      destructive: true,
    });
    if (!closeAnyway) return false;
    session.saver.persistFallbackNow();
  }
  invalidateConsoleList(editorTab.profileId);
  return true;
}

/** Renames the console of an open tab. Resolves "" on success, else the reason to show inline. */
export async function renameConsoleTab(editorTab: EditorTab, rawName: string): Promise<string> {
  if (!editorTab.consoleId) return "This tab is not a saved console";
  const problem = consoleNameProblem(rawName);
  if (problem) return problem;
  try {
    const renamed = await updateConsole(editorTab.consoleId, { name: rawName.trim() });
    setTabTitle(editorTab.id, renamed.name);
    invalidateConsoleList(editorTab.profileId);
    return "";
  } catch (requestError) {
    return requestError instanceof Error ? requestError.message : String(requestError);
  }
}

/** Rename from the Consoles list (the console may not be open). Resolves "" on success, else the reason. */
export async function renameConsoleById(profileId: string, consoleInfo: ConsoleInfo, rawName: string): Promise<string> {
  const openTabForConsole = editorTabs.peek().find((editorTab) => editorTab.consoleId === consoleInfo.id);
  if (openTabForConsole) return renameConsoleTab(openTabForConsole, rawName);
  const problem = consoleNameProblem(rawName);
  if (problem) return problem;
  try {
    await updateConsole(consoleInfo.id, { name: rawName.trim() });
    invalidateConsoleList(profileId);
    return "";
  } catch (requestError) {
    return requestError instanceof Error ? requestError.message : String(requestError);
  }
}

/** Moves a saved console to the trash after confirming; closes its tab if open. */
export async function deleteSavedConsole(profileId: string, consoleInfo: ConsoleInfo): Promise<boolean> {
  const confirmed = await confirmDialog({
    title: "Delete console",
    message: `Move ${consoleInfo.name} to trash?`,
    confirmLabel: "Move to trash",
    destructive: true,
  });
  if (!confirmed) return false;
  const openTabForConsole = editorTabs.peek().find((editorTab) => editorTab.consoleId === consoleInfo.id);
  if (openTabForConsole) {
    sessions.get(openTabForConsole.id)?.saver.dispose();
    removeTab(openTabForConsole.id);
    void closeSession(openTabForConsole.id).catch(() => undefined);
  }
  try {
    await deleteConsole(consoleInfo.id);
    writeFallback(consoleInfo.id, null);
  } catch (requestError) {
    await reportFailure("Could not delete console", requestError);
  }
  invalidateConsoleList(profileId);
  return true;
}

// ---------- startup ----------

async function loadRestoredConsole(editorTab: EditorTab): Promise<void> {
  const consoleId = editorTab.consoleId;
  if (!consoleId) return;
  setRecord(consoleLoadStates, editorTab.id, "loading");
  try {
    const consoleDocument = await fetchConsole(consoleId);
    const fallbackText = readFallback(consoleId);
    const showFallback = fallbackText !== null && fallbackText !== consoleDocument.text;
    editorTab.sql = showFallback ? fallbackText : consoleDocument.text;
    const session = attachConsole(editorTab, consoleDocument);
    if (showFallback) session.saver.touch();
    setRecord(consoleLoadStates, editorTab.id, undefined);
  } catch (requestError) {
    const status = (requestError as { status?: number }).status;
    if (status === 404) {
      // the file was removed outside dbpad: the tab has nothing to edit any more
      removeTab(editorTab.id);
      return;
    }
    setRecord(consoleLoadStates, editorTab.id, "error");
  }
}

/** Retry button of a console tab that failed to load. */
export function retryLoadConsole(editorTab: EditorTab): Promise<void> {
  return loadRestoredConsole(editorTab);
}

/**
 * One-time migration of console tabs saved before consoles were files: empty ones are dropped, the others become
 * `console`, `console_1`, … keeping their database. Marked done only when every conversion succeeded.
 */
async function migrateOldConsoleTabs(): Promise<void> {
  try { if (localStorage.getItem(MIGRATION_DONE_STORAGE_KEY)) return; } catch { return; }
  const plan = planConsoleMigration(editorTabs.peek(), (tabId) => editorTabs.peek().find((editorTab) => editorTab.id === tabId)?.sql ?? "");
  for (const tabId of plan.dropTabIds) {
    removeTab(tabId);
    void closeSession(tabId).catch(() => undefined);
  }
  let allConverted = true;
  for (const tabId of plan.convertTabIds) {
    const editorTab = editorTabs.peek().find((candidate) => candidate.id === tabId);
    if (!editorTab) continue;
    try {
      const created = await createConsole(editorTab.profileId, editorTab.database);
      await saveConsoleText(created.id, editorTab.sql);
      editorTab.consoleId = created.id;
      editorTab.title = created.name;
      editorTabs.value = [...editorTabs.peek()];
      persistTabs();
      localStorage.removeItem(OLD_SQL_STORAGE_PREFIX + tabId);
    } catch {
      allConverted = false;
    }
  }
  if (allConverted) {
    try { localStorage.setItem(MIGRATION_DONE_STORAGE_KEY, "1"); } catch { /* retried next start */ }
  }
}

let started = false;

/** Runs after the profiles loaded: migrates old tabs, loads the open consoles' text and wires the save triggers. */
export async function initializeConsoles(): Promise<void> {
  if (!started) {
    started = true;
    let previousTabId = activeTabId.peek();
    activeTabId.subscribe((newTabId) => {
      // leaving a console saves it right away
      if (previousTabId && previousTabId !== newTabId) void flushConsole(previousTabId);
      previousTabId = newTabId;
    });
    const flushEverything = () => { void flushAllConsoles(); };
    window.addEventListener("blur", flushEverything);
    document.addEventListener("visibilitychange", () => { if (document.visibilityState === "hidden") flushEverything(); });
    const persistBeforeQuit = () => {
      for (const session of sessions.values()) session.saver.persistFallbackNow();
      flushEverything();
    };
    window.addEventListener("beforeunload", persistBeforeQuit);
    window.addEventListener("pagehide", persistBeforeQuit);
  }
  await migrateOldConsoleTabs();
  await Promise.all(editorTabs.peek().filter((editorTab) => editorTab.consoleId && !sessions.has(editorTab.id)).map(loadRestoredConsole));
}

