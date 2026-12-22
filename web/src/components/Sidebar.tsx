import { Plus } from "lucide-preact";
import { profiles } from "../state/store";
import { openNewConnectionForm } from "../state/profiles";
import { sidebarWidth } from "../state/layout";
import { Explorer, ExplorerHeader } from "./explorer/Explorer";

export function Sidebar() {
  return (
    <aside
      class="flex h-full shrink-0 flex-col overflow-hidden border-r border-line bg-bg-1"
      style={{ width: sidebarWidth.value }}
      data-testid="sidebar"
    >
      <div class="flex shrink-0 items-center justify-between px-3 py-2">
        <span class="text-[11px] font-semibold uppercase tracking-wide text-fg-muted">Connections</span>
        <span class="flex items-center">
          <ExplorerHeader />
          <button class="btn !p-0.5" title="New connection" aria-label="New connection" onClick={openNewConnectionForm}>
            <Plus size={14} />
          </button>
        </span>
      </div>
      {profiles.value.length === 0 && (
        <div class="flex flex-col items-start gap-2 px-3 py-2 text-fg-muted" data-testid="sidebar-empty">
          <span>No connections yet.</span>
          <button class="btn !bg-accent !text-white" onClick={openNewConnectionForm}>New connection</button>
        </div>
      )}
      <Explorer />
    </aside>
  );
}
