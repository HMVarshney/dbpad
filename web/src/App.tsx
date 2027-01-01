import { useEffect, useState } from "preact/hooks";
import { ChatPanel } from "./components/chat/ChatPanel";
import { AppDialog } from "./components/AppDialog";
import { ConnectionForm } from "./components/ConnectionForm";
import { EditorPane } from "./components/EditorPane";
import { ExportDataDialog } from "./components/ExportDataDialog";
import { ExportDumpDialog } from "./components/ExportDumpDialog";
import { FilePreviewDialog } from "./components/FilePreviewDialog";
import { JobPanel } from "./components/JobPanel";
import { RestoreDialog } from "./components/RestoreDialog";
import { ToolsDialog } from "./components/ToolsDialog";
import { ActivityDialog } from "./components/ActivityDialog";
import { activityDialog, exportDataDialog, exportDumpDialog, restoreDialog, toolsDialog } from "./state/dumpDialogs";
import { HistoryPanel } from "./components/HistoryPanel";
import { Home } from "./components/Home";
import { Sidebar } from "./components/Sidebar";
import { Splitter } from "./components/Splitter";
import { filePreview } from "./state/filePreview";
import { focusExplorerSearch } from "./components/explorer/SearchPanel";
import { persistChatPanelWidth, persistSidebarWidth, resizeChatPanel, resizeSidebar } from "./state/layout";
import { chatOpen, toggleChat } from "./state/chat";
import { isChatShortcut } from "./components/chat/chatShortcut";
import { isMac } from "./platform";
import { ChatToggle, TabBar } from "./components/TabBar";
import { ConsolePicker, RenameConsoleDialog } from "./components/ConsoleDialogs";
import { initializeConsoles } from "./state/consoles";
import { TablePane } from "./components/TablePane";
import { RedisKeyPane } from "./components/redis/RedisKeyPane";
import {
  activeTab, editorTabs, historyOpen, profilesLoaded,
} from "./state/store";
import { ImportUrlsDialog } from "./components/ImportUrlsDialog";
import { connectionForm, importUrlsOpen, reloadProfiles } from "./state/profiles";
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
      if (isChatShortcut(keyboardEvent, isMac)) {
        keyboardEvent.preventDefault();
        toggleChat();
      } else if (pressedKey === "t") {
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
    <div class="relative flex h-full bg-canvas pb-2 pr-2">
      <Sidebar />
      <Splitter orientation="vertical" onDrag={resizeSidebar} onDragEnd={persistSidebarWidth} />
      <main class={`flex flex-1 flex-col ${chatOpen.value ? "min-w-[240px]" : "min-w-0"}`}>
        <TabBar />
        {loadError && <div class="bg-danger/15 px-3 py-1 text-danger">Failed to load profiles: {loadError}</div>}
        {profilesLoaded.value && editorTabs.value.map((editorTab) => (
          editorTab.kind === "table"
            ? <TablePane key={editorTab.id} editorTab={editorTab} active={editorTab.id === currentTab?.id} />
            : editorTab.kind === "redisKey"
              ? <RedisKeyPane key={editorTab.id} editorTab={editorTab} active={editorTab.id === currentTab?.id} />
              : <EditorPane key={editorTab.id} editorTab={editorTab} active={editorTab.id === currentTab?.id} />
        ))}
        {!currentTab && profilesLoaded.value && <Home />}
      </main>
      {historyOpen.value && currentTab && <HistoryPanel profileId={currentTab.profileId} />}
      {chatOpen.value && (
        <>
          <Splitter orientation="vertical" testId="chat-splitter" onDrag={resizeChatPanel} onDragEnd={persistChatPanelWidth} />
          <ChatPanel />
        </>
      )}
      <ChatToggle />
      {activityDialog.value && <ActivityDialog key={activityDialog.value.profileId} profileId={activityDialog.value.profileId} />}
      <ConsolePicker />
      <RenameConsoleDialog />
      {restoreDialog.value && <RestoreDialog key={`${restoreDialog.value.profileId}/${restoreDialog.value.database}`} {...restoreDialog.value} />}
      {exportDumpDialog.value && <ExportDumpDialog {...exportDumpDialog.value} />}
      {exportDataDialog.value && <ExportDataDialog source={exportDataDialog.value} />}
      {toolsDialog.value && <ToolsDialog />}
      {filePreview.value && <FilePreviewDialog key={`${filePreview.value.profileId}/${filePreview.value.path}`} preview={filePreview.value} />}
      {importUrlsOpen.value && <ImportUrlsDialog />}
      <JobPanel />
      {connectionForm.value &&<ConnectionForm request={connectionForm.value} onClose={() => { connectionForm.value = null; }} />}
      {/* last, so a question asked by a form is on top of it */}
      <AppDialog />
    </div>
  );
}
