import { Lock, Plus } from "lucide-preact";
import { modifierLabel, shiftLabel } from "../platform";
import { openConnectionTab } from "../state/explorer";
import { openNewConnectionForm } from "../state/profiles";
import { profiles } from "../state/store";
import { EngineTile, engineLabel } from "./EngineTile";
import { connectionSectionOf } from "./explorer/flatten";
import { LogoMark } from "./LogoMark";

const SECTIONS = [{ id: "prod", label: "Production" }, { id: "dev", label: "Development" }, { id: "local", label: "Local" }] as const;
const SHORTCUTS = [
  { keys: `${modifierLabel}T`, label: "New console" },
  { keys: `${modifierLabel}${shiftLabel}F`, label: "Find a table" },
  { keys: `${modifierLabel}Enter`, label: "Run statement" },
];

/** Shown while no tab is open: every connection as a card that opens a console. */
export function Home() {
  const isEmpty = profiles.value.length === 0;
  return (
    <div class="pane min-h-0 flex-1 overflow-auto" data-testid="home">
      <div class="mx-auto flex min-h-full max-w-[920px] flex-col justify-center gap-7 px-8 py-10">
        <div class="flex items-center gap-5">
          <LogoMark size={64} />
          <div class="min-w-0 flex-1">
            <h1 class="m-0 text-[26px] font-semibold leading-tight tracking-tight">{isEmpty ? "Add your first connection" : "Where to?"}</h1>
            <p class="m-0 mt-1 text-[14px] text-fg-muted">
              {isEmpty ? "Postgres, ClickHouse and Redis. Passwords stay in your Keychain." : "Pick a connection to open a console."}
            </p>
          </div>
          <button class="btn-primary" onClick={openNewConnectionForm}><Plus size={14} /> New connection</button>
        </div>
        {SECTIONS.map((section) => {
          const sectionProfiles = profiles.value.filter((profile) => connectionSectionOf(profile) === section.id);
          if (sectionProfiles.length === 0) return null;
          return (
            <section key={section.id}>
              <h2 class={`m-0 mb-2 text-[13px] font-semibold ${section.id === "prod" ? "text-danger" : "text-fg-muted"}`}>{section.label}</h2>
              <div class="grid grid-cols-[repeat(auto-fill,minmax(230px,1fr))] gap-2.5">
                {sectionProfiles.map((profile) => (
                  <button
                    key={profile.id} data-testid="home-connection" title={`Open a console on ${profile.name}`}
                    class="flex min-w-0 items-center gap-3 rounded-xl border border-line bg-panel p-3 text-left transition-colors hover:border-accent hover:bg-bg-3 focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
                    onClick={() => void openConnectionTab(profile)}
                  >
                    <EngineTile profile={profile} size={36} />
                    <span class="min-w-0 flex-1">
                      <span class="flex items-center gap-1.5">
                        <span class="truncate font-semibold">{profile.name}</span>
                        {profile.readOnly && <Lock size={11} class="shrink-0 text-fg-muted" aria-label="read-only" />}
                      </span>
                      <span class="block truncate text-[12px] text-fg-muted">
                        {[engineLabel(profile.kind), profile.kind === "redis" ? "" : profile.database].filter(Boolean).join(" · ")}
                      </span>
                      <span class="block truncate text-[12px] text-fg-muted" title={profile.host}>{profile.host}</span>
                    </span>
                  </button>
                ))}
              </div>
            </section>
          );
        })}
        {!isEmpty && (
          <div class="flex flex-wrap gap-x-6 gap-y-2 text-[12px] text-fg-muted">
            {SHORTCUTS.map((shortcut) => (
              <span key={shortcut.label} class="flex items-center gap-2">
                <kbd class="rounded border border-control bg-field px-1.5 py-0.5 font-sans text-[11px] text-fg">{shortcut.keys}</kbd>
                {shortcut.label}
              </span>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
