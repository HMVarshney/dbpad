import { closeSession } from "../api";
import { confirmDialog } from "./dialogs";
import { finishConsoleOnClose, saveConsoleDatabase } from "./consoles";
import { countPendingChanges } from "./edits";
import { redisKeyPendingCount } from "./redisKeyTab";
import { openConnectionTab, selectedProfile } from "./explorer";
import { openNewConnectionForm } from "./profiles";
import { cancelRunning } from "./runner";
import { activeTab, editorTabs, findProfile, removeTab, runtimeFor, setTabDatabase, type EditorTab } from "./store";

/** What closing the tab would lose; empty when it can close silently. */
function lossesOnClose(editorTab: EditorTab): string[] {
  const tabRuntime = runtimeFor(editorTab.id);
  const losses: string[] = [];
  if (tabRuntime.runningQueryId.peek() !== null) losses.push("A statement is running. Cancel it and close?");
  const pendingChanges = editorTab.kind === "redisKey"
    ? redisKeyPendingCount(editorTab) : countPendingChanges(tabRuntime.resultTabs.peek());
  if (pendingChanges > 0) {
    losses.push(`${pendingChanges} pending change${pendingChanges === 1 ? "" : "s"} will be discarded.`);
  }
  if (tabRuntime.inTransaction.peek()) losses.push("This tab has an open transaction. Closing rolls it back.");
  return losses;
}

/** Closes immediately unless something would be lost (running statement, pending edits, open transaction). */
export async function closeTab(editorTab: EditorTab): Promise<void> {
  const losses = lossesOnClose(editorTab);
  if (losses.length > 0) {
    const confirmed = await confirmDialog({
      title: `Close "${editorTab.title}"?`,
      message: losses.join("\n\n"),
      confirmLabel: "Close tab",
      destructive: true,
    });
    if (!confirmed) return;
    // saving the console below can take a while or ask again: a batch must not keep sending statements meanwhile
    runtimeFor(editorTab.id).activeBatch?.cancel();
  }
  // saved consoles: empty -> deleted, otherwise saved and kept (DDL tabs are just discarded)
  if (!(await finishConsoleOnClose(editorTab))) return;
  removeTab(editorTab.id);
  if (editorTab.kind !== "redisKey") void closeSession(editorTab.id).catch(() => undefined); // Redis has no per-tab sessions
}

/** Closes every tab of a profile without asking (the caller already confirmed); sessions are closed server-side. */
export function closeTabsForProfile(profileId: string): void {
  for (const editorTab of editorTabs.peek()) {
    if (editorTab.profileId !== profileId) continue;
    removeTab(editorTab.id);
    void closeSession(editorTab.id).catch(() => undefined);
  }
}

/** Closes the tabs one after another (each may ask to confirm); stops at the first one the user keeps. */
async function closeTabsInOrder(tabsToClose: readonly EditorTab[]): Promise<void> {
  for (const tabToClose of tabsToClose) {
    if (!editorTabs.peek().includes(tabToClose)) continue;
    await closeTab(tabToClose);
    if (editorTabs.peek().includes(tabToClose)) return;
  }
}

/** Every tab except `keptTab` and the pinned ones. */
export async function closeOtherTabs(keptTab: EditorTab): Promise<void> {
  await closeTabsInOrder(editorTabs.peek().filter((editorTab) => editorTab !== keptTab && !editorTab.pinned));
}

/** Every tab except the pinned ones. */
export async function closeAllTabs(): Promise<void> {
  await closeTabsInOrder(editorTabs.peek().filter((editorTab) => !editorTab.pinned));
}

export function openTabForCurrentProfile(): void {
  const currentTab = activeTab();
  const profile = currentTab ? findProfile(currentTab.profileId) : undefined;
  const target = profile ?? selectedProfile.value;
  if (target) void openConnectionTab(target);
  else openNewConnectionForm();
}

/**
 * Switches the tab's default database. The server closes and reopens the tab's session on the new database at the
 * next run, so an open transaction (or a running statement) is only dropped after the user confirms.
 * Returns false when the user cancelled.
 */
export async function changeTabDatabase(editorTab: EditorTab, database: string): Promise<boolean> {
  if (database === editorTab.database) return true;
  const tabRuntime = runtimeFor(editorTab.id);
  const isRunning = tabRuntime.runningQueryId.peek() !== null;
  const isInTransaction = tabRuntime.inTransaction.peek();
  if (isRunning || isInTransaction) {
    const confirmed = await confirmDialog({
      title: `Switch to "${database}"?`,
      message: isInTransaction
        ? "Switching database ends this tab's session: the open transaction is rolled back."
        : "Switching database ends this tab's session: the running statement is cancelled.",
      confirmLabel: "Switch database",
      destructive: true,
    });
    if (!confirmed) return false;
    if (tabRuntime.runningQueryId.peek() !== null) await cancelRunning(editorTab);
    await closeSession(editorTab.id).catch(() => undefined);
    tabRuntime.inTransaction.value = false;
  }
  setTabDatabase(editorTab.id, database);
  saveConsoleDatabase(editorTab);
  return true;
}

/** Redis consoles have no session: the database selector just sets the index the next command runs on. */
export function changeRedisConsoleDatabase(editorTab: EditorTab, databaseIndex: string): void {
  if (databaseIndex === editorTab.database) return;
  setTabDatabase(editorTab.id, databaseIndex);
  saveConsoleDatabase(editorTab);
}
