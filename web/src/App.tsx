import { useEffect, useState } from "preact/hooks";
import { AppDialog } from "./components/AppDialog";
import { ConnectionForm } from "./components/ConnectionForm";
import { EditorPane } from "./components/EditorPane";
import { ExportDataDialog } from "./components/ExportDataDialog";
import { ExportDumpDialog } from "./components/ExportDumpDialog";
import { JobPanel } from "./components/JobPanel";
import { RestoreDialog } from "./components/RestoreDialog";
import { ToolsDialog } from "./components/ToolsDialog";
import { ActivityDialog } from "./components/ActivityDialog";
import { activityDialog, exportDataDialog, exportDumpDialog, restoreDialog, toolsDialog } from "./state/dumpDialogs";
import { HistoryPanel } from "./components/HistoryPanel";
import { Sidebar } from "./components/Sidebar";
import { Splitter } from "./components/Splitter";
import { focusExplorerSearch } from "./components/explorer/SearchPanel";
import { persistSidebarWidth, resizeSidebar } from "./state/layout";
import { TabBar } from "./components/TabBar";
import { ConsolePicker, RenameConsoleDialog } from "./components/ConsoleDialogs";
import { initializeConsoles } from "./state/consoles";
import { TablePane } from "./components/TablePane";
import { RedisKeyPane } from "./components/redis/RedisKeyPane";
import {
  activeTab, editorTabs, historyOpen, profiles, profilesLoaded,
} from "./state/store";
import { connectionForm, openNewConnectionForm, reloadProfiles } from "./state/profiles";
import { closeTab, openTabForCurrentProfile } from "./state/tabActions";

export function App() {
  const [loadError, setLoadError] = useState("");

  useEffect(() => {
    reloadProfiles()
      .then(() => initializeConsoles())
      .catch((requestError: Error) => setLoadError(requestError.message));
  }, []);

  useEffect(() => {
    const handleKeyDown = (keyboardEvent: KeyboardEvent) => {
      if (!(keyboardEvent.metaKey || keyboardEvent.ctrlKey) || keyboardEvent.altKey) return;
      const pressedKey = keyboardEvent.key.toLowerCase();
      if (pressedKey === "t") {
        keyboardEvent.preventDefault();
        openTabForCurrentProfile();
      } else if ((pressedKey === "f" && keyboardEvent.shiftKey) || (pressedKey === "o" && !keyboardEvent.shiftKey)) {
        keyboardEvent.preventDefault();
        focusExplorerSearch();
      } else if (pressedKey === "w") {
        keyboardEvent.preventDefault();
        const currentTab = activeTab();
        if (currentTab) void closeTab(currentTab);
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, []);

  const currentTab = activeTab();
  return (
    <div class="flex h-full">
      <Sidebar />
      <Splitter orientation="vertical" onDrag={resizeSidebar} onDragEnd={persistSidebarWidth} />
      <main class="flex min-w-0 flex-1 flex-col">
        <TabBar />
        {loadError && <div class="bg-red-950/50 px-3 py-1 text-red-400">Failed to load profiles: {loadError}</div>}
        {profilesLoaded.value && editorTabs.value.map((editorTab) => (
          editorTab.kind === "table"
            ? <TablePane key={editorTab.id} editorTab={editorTab} active={editorTab.id === currentTab?.id} />
            : editorTab.kind === "redisKey"
              ? <RedisKeyPane key={editorTab.id} editorTab={editorTab} active={editorTab.id === currentTab?.id} />
              : <EditorPane key={editorTab.id} editorTab={editorTab} active={editorTab.id === currentTab?.id} />
        ))}
        {!currentTab && profilesLoaded.value && profiles.value.length === 0 && (
          <div class="flex flex-1 flex-col items-center justify-center gap-3 text-fg-muted">
            <span class="text-base">Add a connection to get started</span>
            <button class="btn !bg-accent !px-3 !py-1.5 !text-white" onClick={openNewConnectionForm}>
              New connection
            </button>
          </div>
        )}
        {!currentTab && profiles.value.length > 0 && (
          <div class="flex flex-1 items-center justify-center text-fg-muted">Click a connection (or double-click a table) to open an editor.</div>
        )}
      </main>
      {historyOpen.value && currentTab && <HistoryPanel profileId={currentTab.profileId} />}
      {activityDialog.value && <ActivityDialog key={activityDialog.value.profileId} profileId={activityDialog.value.profileId} />}
      <AppDialog />
      <ConsolePicker />
      <RenameConsoleDialog />
      {restoreDialog.value && <RestoreDialog key={`${restoreDialog.value.profileId}/${restoreDialog.value.database}`} {...restoreDialog.value} />}
      {exportDumpDialog.value && <ExportDumpDialog {...exportDumpDialog.value} />}
      {exportDataDialog.value && <ExportDataDialog source={exportDataDialog.value} />}
      {toolsDialog.value && <ToolsDialog />}
      <JobPanel />
      {connectionForm.value &&<ConnectionForm request={connectionForm.value} onClose={() => { connectionForm.value = null; }} />}
    </div>
  );
}
