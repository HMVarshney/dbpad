import { useEffect, useState } from "preact/hooks";
import { renameConsoleTab } from "../state/consoles";
import { KeyRound, MessageSquare, Pin, Plus, SquareTerminal, Table2, X } from "lucide-preact";
import { activeTab, activeTabId, editorTabs, findProfile, historyOpen, profileColor, selectTab, setTabPinned, type EditorTab } from "../state/store";
import { tableTabLabels, tableTabTooltip } from "../state/tabModel";
import { modifierLabel } from "../platform";
import { chatOpen, toggleChat } from "../state/chat";
import { closeAllTabs, closeOtherTabs, closeTab, openTabForCurrentProfile } from "../state/tabActions";
import { showContextMenu } from "./explorer/ContextMenu";

function tableIdentities(tabs: readonly EditorTab[]) {
  return tabs.flatMap((editorTab) => (editorTab.kind === "table" && editorTab.table
    ? [{ id: editorTab.id, profileId: editorTab.profileId, database: editorTab.database, table: editorTab.table }] : []));
}

function tabMenuItems(editorTab: EditorTab, startRename: () => void) {
  const hasUnpinnedOthers = editorTabs.value.some((otherTab) => otherTab !== editorTab && !otherTab.pinned);
  return [
    // only saved consoles have a name to change (table, key and DDL tabs are named after what they show)
    ...(editorTab.consoleId ? [{ label: "Rename…", onSelect: startRename }] : []),
    editorTab.pinned
      ? { label: "Unpin tab", onSelect: () => setTabPinned(editorTab.id, false) }
      : { label: "Pin tab", onSelect: () => setTabPinned(editorTab.id, true) },
    { label: "Close tab", separatorBefore: true, onSelect: () => { void closeTab(editorTab); } },
    {
      label: "Close other tabs", disabled: !hasUnpinnedOthers, title: "Pinned tabs stay open",
      onSelect: () => { void closeOtherTabs(editorTab); },
    },
    {
      label: "Close all tabs", disabled: !editorTabs.value.some((otherTab) => !otherTab.pinned), title: "Pinned tabs stay open",
      onSelect: () => { void closeAllTabs(); },
    },
  ];
}

/** Connection colour on every tab, so prod stays red. */
function tabIconColor(isActive: boolean, tabColor: string | undefined): string {
  return tabColor ?? (isActive ? "rgb(var(--link))" : "rgb(var(--fg-muted))");
}

interface RenameDraft { tabId: string; draft: string; problem: string }

export function TabBar() {
  // double-clicking a saved console's title edits its name in place; an invalid name stays open with the reason
  const [renaming, setRenaming] = useState<RenameDraft | undefined>(undefined);
  const commitRename = async (editorTab: EditorTab, draft: string) => {
    const problem = await renameConsoleTab(editorTab, draft);
    if (problem) setRenaming({ tabId: editorTab.id, draft, problem });
    else setRenaming(undefined);
  };
  // keep the active tab visible when the strip overflows (the scrollbar is hidden)
  useEffect(() => {
    document.querySelector('[data-testid="tab"][aria-selected="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [activeTabId.value, editorTabs.value.length]);
  const tableLabels = tableTabLabels(tableIdentities(editorTabs.value), (profileId) => findProfile(profileId)?.name ?? profileId);
  return (
    <div class="flex h-10 shrink-0 items-center gap-1">
      <div
        class="tab-strip flex h-10 min-w-0 flex-1 items-center gap-1 overflow-x-auto"
        onWheel={(wheelEvent) => {
          // a plain mouse wheel only scrolls vertically; turn it into sideways tab scrolling
          if (wheelEvent.deltaX !== 0) return;
          wheelEvent.currentTarget.scrollLeft += wheelEvent.deltaY;
        }}
      >
        {editorTabs.value.map((editorTab) => {
          const profile = findProfile(editorTab.profileId);
          const tabColor = profileColor(profile);
          const isActive = editorTab.id === activeTabId.value;
          const isTable = editorTab.kind === "table" && editorTab.table !== undefined;
          const isRedisKey = editorTab.kind === "redisKey" && editorTab.redisKey !== undefined;
          const label = isTable ? tableLabels.get(editorTab.id) ?? editorTab.title : editorTab.title;
          const tooltip = isTable && editorTab.table
            ? tableTabTooltip(profile?.name ?? "", editorTab.database, editorTab.table)
            : isRedisKey ? [profile?.name, `db${editorTab.database}`, editorTab.redisKey?.key].filter((part) => part).join(" · ")
              : [profile?.name, editorTab.database, editorTab.title].filter((part) => part).join(" · ");
          const KindIcon = isRedisKey ? KeyRound : isTable ? Table2 : SquareTerminal;
          return (
            <div
              key={editorTab.id}
              class={`tab-pill group relative flex h-[30px] max-w-[280px] shrink-0 cursor-pointer items-center gap-1.5 pl-2.5 pr-1.5 ${
                isActive ? "text-fg" : "text-fg-muted hover:bg-bg-3"
              }`}
              title={tooltip}
              data-testid="tab"
              aria-selected={isActive}
              data-tab-kind={editorTab.kind}
              onClick={() => selectTab(editorTab.id)}
              onAuxClick={(mouseEvent) => { if (mouseEvent.button === 1 && !editorTab.pinned) void closeTab(editorTab); }}
              onContextMenu={(mouseEvent) => showContextMenu(mouseEvent, tabMenuItems(
                editorTab, () => setRenaming({ tabId: editorTab.id, draft: editorTab.title, problem: "" }),
              ))}
            >
              <KindIcon size={13} class="shrink-0" style={{ color: tabIconColor(isActive, tabColor) }} data-testid="tab-icon" />
              {isTable && editorTab.table && editorTab.table.schema !== "" && (
                <span class="-mr-1.5 max-w-[80px] truncate text-fg-muted" data-testid="tab-schema">{editorTab.table.schema}.</span>
              )}
              {renaming?.tabId === editorTab.id ? (
                <span class="relative flex items-center">
                  <input
                    ref={(input) => input?.focus()} data-testid="tab-rename-input"
                    class="w-32 rounded border border-control bg-field px-1 text-fg" value={renaming.draft}
                    onClick={(clickEvent) => clickEvent.stopPropagation()}
                    onInput={(inputEvent) => setRenaming({ tabId: editorTab.id, draft: inputEvent.currentTarget.value, problem: "" })}
                    onBlur={() => setRenaming(undefined)}
                    onKeyDown={(keyboardEvent) => {
                      keyboardEvent.stopPropagation();
                      if (keyboardEvent.key === "Escape") setRenaming(undefined);
                      if (keyboardEvent.key === "Enter") void commitRename(editorTab, renaming.draft);
                    }}
                  />
                  {renaming.problem && (
                    <span
                      class="absolute left-0 top-full z-50 mt-1 whitespace-nowrap rounded border border-danger/60 bg-bg-2 px-2 py-0.5 text-danger"
                      role="alert" data-testid="tab-rename-error"
                    >{renaming.problem}</span>
                  )}
                </span>
              ) : (
                <span
                  class="truncate" data-testid="tab-title"
                  onDblClick={editorTab.consoleId ? (clickEvent) => {
                    clickEvent.stopPropagation();
                    setRenaming({ tabId: editorTab.id, draft: editorTab.title, problem: "" });
                  } : undefined}
                >{label}</span>
              )}
              {(isTable || isRedisKey) && profile && (
                <span class="max-w-[90px] truncate text-fg-muted" data-testid="tab-connection">[{profile.name}]</span>
              )}
              {!isTable && !isRedisKey && editorTab.database && profile?.kind !== "redis" && profile?.kind !== "s3" && (
                <span class="truncate text-fg-muted" data-testid="tab-database">· {editorTab.database}</span>
              )}
              {editorTab.pinned ? (
                <button
                  class="btn !p-0.5 text-link" aria-label="Unpin tab" title="Unpin tab" data-testid="tab-unpin"
                  onClick={(clickEvent) => { clickEvent.stopPropagation(); setTabPinned(editorTab.id, false); }}
                >
                  <Pin size={12} />
                </button>
              ) : (
                <button
                  class="btn !p-0.5 opacity-50 hover:opacity-100"
                  aria-label="Close tab"
                  onClick={(clickEvent) => { clickEvent.stopPropagation(); void closeTab(editorTab); }}
                >
                  <X size={12} />
                </button>
              )}
            </div>
          );
        })}
        <button
          class="btn sticky right-0 shrink-0 bg-canvas" data-testid="new-query" onClick={openTabForCurrentProfile}
          title={`New query on the current connection (${modifierLabel}T)`}
        ><Plus size={14} /> New query</button>
      </div>
      {/* room for ChatToggle; an open side panel leaves that corner free already */}
      {!chatOpen.value && !(historyOpen.value && activeTab()) && <div class="w-[30px] shrink-0" />}
    </div>
  );
}

/** Stays in the window's corner, outside the tab bar, which gets narrower when a side panel opens. */
export function ChatToggle() {
  return (
    <div class="absolute right-2 top-0 flex h-10 items-center">
      <button
        type="button" class={`btn ${chatOpen.value ? "!bg-bg-3" : ""}`} data-testid="chat-toggle" aria-label="AI chat"
        aria-pressed={chatOpen.value} title={`AI chat (${modifierLabel}L)`} onClick={toggleChat}
      ><MessageSquare size={14} /></button>
    </div>
  );
}
