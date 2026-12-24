import { useState } from "preact/hooks";
import { ChevronDown, ChevronRight, RefreshCw, SquareTerminal } from "lucide-preact";
import { consoleRows, consolesPanelOpen, refreshConnection, selectedProfile, toggleConsolesPanel } from "../../state/explorer";
import { consoleLists } from "../../state/consoles";
import { consolesPanelHeight, persistConsolesPanelHeight, resizeConsolesPanel } from "../../state/layout";
import { Splitter } from "../Splitter";
import type { Profile } from "../../types";
import { PasswordDialog } from "../PasswordDialog";
import { DatabasePicker } from "./DatabasePicker";
import { ContextMenu } from "./ContextMenu";
import { ExplorerTree } from "./ExplorerTree";
import { SearchBox, SearchResults } from "./SearchPanel";

/** Header actions row: the refresh button re-reads the selected connection (explicit only; nothing refreshes on its own). */
export function ExplorerHeader() {
  const profile = selectedProfile.value;
  const canRefresh = profile !== undefined;
  return (
    <button
      class="btn !p-1" disabled={!canRefresh} data-testid="explorer-refresh"
      title={profile ? `Refresh ${profile.name} (${profile.kind === "redis" ? "databases and expanded keys" : profile.kind === "s3" ? "folders and file indexes" : "table list, search index"})` : "Refresh"} aria-label="Refresh connection"
      onClick={() => { if (profile) void refreshConnection(profile.id); }}
    >
      <RefreshCw size={13} />
    </button>
  );
}

/**
 * Saved consoles, docked at the bottom of the sidebar: the header stays put and the list opens upward from it
 * (the connections tree above gives up the height). Only connections that have consoles are listed.
 */
function ConsolesPanel({ onSetPassword }: { onSetPassword: (profile: Profile) => void }) {
  const isOpen = consolesPanelOpen.value;
  const rows = consoleRows.value;
  let totalConsoles = 0;
  for (const consoleList of consoleLists.value.values()) if (consoleList.status === "loaded") totalConsoles += consoleList.value.length;
  return (
    <div class="flex shrink-0 flex-col" data-testid="consoles-panel">
      {isOpen && <Splitter onDrag={resizeConsolesPanel} onDragEnd={persistConsolesPanelHeight} />}
      <button
        class="flex w-full items-center gap-1.5 rounded px-3 py-1.5 text-left hover:bg-bg-3" data-testid="consoles-panel-toggle"
        aria-expanded={isOpen} onClick={toggleConsolesPanel}
      >
        {isOpen ? <ChevronDown size={12} class="text-fg-muted" /> : <ChevronRight size={12} class="text-fg-muted" />}
        <SquareTerminal size={13} class="text-fg-muted" />
        <span class="font-semibold">Consoles</span>
        {isOpen && totalConsoles > 0 && <span class="text-[11px] text-fg-muted/70">{totalConsoles}</span>}
      </button>
      {isOpen && (
        <div class="flex flex-col" style={{ height: consolesPanelHeight.value, minHeight: 96, maxHeight: "70vh" }}>
          {rows.length === 0 ? (
            <div class="px-3 py-2 text-fg-muted" data-testid="consoles-empty">No saved consoles yet.</div>
          ) : (
            <ExplorerTree onSetPassword={onSetPassword} rows={rows} testId="consoles-tree" />
          )}
        </div>
      )}
    </div>
  );
}

/** Connections tree + per-connection search. Fills the height the sidebar gives it. */
export function Explorer() {
  const [passwordProfile, setPasswordProfile] = useState<Profile | null>(null);
  const profile = selectedProfile.value;
  return (
    <div class="flex min-h-0 flex-1 flex-col">
      {profile && profile.kind !== "s3" && <SearchBox profile={profile} />}
      {profile && profile.kind !== "s3" && <SearchResults profile={profile} />}
      <ExplorerTree onSetPassword={setPasswordProfile} />
      <ConsolesPanel onSetPassword={setPasswordProfile} />
      <ContextMenu />
      <DatabasePicker />
      {passwordProfile && <PasswordDialog profile={passwordProfile} onClose={() => setPasswordProfile(null)} />}
    </div>
  );
}
