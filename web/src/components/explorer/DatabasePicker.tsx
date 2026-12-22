import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { Search } from "lucide-preact";
import {
  applyDatabaseSelection, databasePicker, databaseSelections, knownDatabaseInfos,
} from "../../state/explorer";
import { findProfile } from "../../state/store";
import {
  DATABASE_FILTER_THRESHOLD, defaultDatabaseOf, draftFromSelection, filterDatabaseNames, setAllDatabases,
  toggleDatabase, type DatabaseSelection,
} from "./databaseSelection";

/** DataGrip-style "choose databases" popover under a connection row. Enter / outside click applies, Esc cancels. */
export function DatabasePicker() {
  const picker = databasePicker.value;
  if (!picker) return null;
  return <DatabasePickerBody key={picker.profileId} profileId={picker.profileId} anchorTop={picker.anchorTop} />;
}

function DatabasePickerBody({ profileId, anchorTop }: { profileId: string; anchorTop: number }) {
  const profile = findProfile(profileId);
  const databases = knownDatabaseInfos(profileId);
  const [draft, setDraft] = useState<DatabaseSelection | null>(null);
  const [filterText, setFilterText] = useState("");
  const popoverRef = useRef<HTMLDivElement>(null);
  const currentDraft = draft ?? draftFromSelection(databases, databaseSelections.value[profileId]);
  const draftRef = useRef(currentDraft);
  draftRef.current = currentDraft;
  const loaded = databases.length > 0;
  const loadedRef = useRef(loaded);
  loadedRef.current = loaded;

  const [top, setTop] = useState(anchorTop + 2);
  // keep the popover inside the window when its row is near the bottom
  useLayoutEffect(() => {
    const popoverHeight = popoverRef.current?.getBoundingClientRect().height ?? 0;
    setTop(Math.max(8, Math.min(anchorTop + 2, window.innerHeight - popoverHeight - 8)));
  }, [anchorTop, loaded, databases.length, filterText]);

  const close = () => { databasePicker.value = null; };
  const apply = () => {
    if (loadedRef.current) applyDatabaseSelection(profileId, draftRef.current);
    close();
  };

  useEffect(() => {
    const applyOnOutsidePointer = (pointerEvent: PointerEvent) => {
      if (popoverRef.current?.contains(pointerEvent.target as Node)) return;
      apply();
    };
    const handleKey = (keyboardEvent: KeyboardEvent) => {
      if (keyboardEvent.key === "Escape") { keyboardEvent.stopPropagation(); close(); }
      else if (keyboardEvent.key === "Enter") { keyboardEvent.preventDefault(); keyboardEvent.stopPropagation(); apply(); }
    };
    window.addEventListener("pointerdown", applyOnOutsidePointer, true);
    window.addEventListener("keydown", handleKey, true);
    return () => {
      window.removeEventListener("pointerdown", applyOnOutsidePointer, true);
      window.removeEventListener("keydown", handleKey, true);
    };
  }, []);

  if (!profile) return null;
  const defaultDatabase = defaultDatabaseOf(databases);
  const checked = new Set(currentDraft.all ? databases.map((database) => database.name) : currentDraft.names);
  const shownDatabases = filterDatabaseNames(databases, filterText);
  const rowClass = "flex cursor-pointer items-center gap-2 px-3 py-0.5 hover:bg-bg-3";

  return (
    <div
      ref={popoverRef}
      data-testid="database-picker"
      class="fixed left-2 z-50 flex max-h-[60vh] w-72 flex-col rounded border border-line bg-bg-2 shadow-xl"
      style={{ top }}
    >
      {!loaded && <div class="px-3 py-2 text-fg-muted">Loading databases…</div>}
      {loaded && databases.length > DATABASE_FILTER_THRESHOLD && (
        <div class="relative flex shrink-0 items-center border-b border-line p-1.5">
          <Search size={12} class="pointer-events-none absolute left-3 text-fg-muted" />
          <input
            data-testid="database-filter" autoFocus
            class="w-full rounded border border-line bg-bg-0 py-0.5 pl-6 pr-2 text-fg outline-none focus:border-accent"
            placeholder="Filter databases" value={filterText}
            autoCapitalize="off" autoCorrect="off" spellcheck={false}
            onInput={(inputEvent) => setFilterText((inputEvent.currentTarget as HTMLInputElement).value)}
          />
        </div>
      )}
      {loaded && (
        <div class="min-h-0 flex-1 overflow-auto py-1">
          <label class={rowClass}>
            <input
              type="checkbox" data-testid="database-all" checked={currentDraft.all}
              onChange={(changeEvent) => setDraft(setAllDatabases(currentDraft, (changeEvent.currentTarget as HTMLInputElement).checked))}
            />
            <span class="font-medium">All databases</span>
          </label>
          {defaultDatabase && (
            <label class={rowClass}>
              <input
                type="checkbox" data-testid="database-default" checked={checked.has(defaultDatabase.name)}
                onChange={() => setDraft(toggleDatabase(currentDraft, databases, defaultDatabase.name))}
              />
              <span class="truncate">{`Default database (${defaultDatabase.name})`}</span>
            </label>
          )}
          <div class="my-1 border-t border-line" />
          {shownDatabases.map((database) => (
            <label key={database.name} class={rowClass}>
              <input
                type="checkbox" data-testid="database-option" data-name={database.name} checked={checked.has(database.name)}
                onChange={() => setDraft(toggleDatabase(currentDraft, databases, database.name))}
              />
              <span class="truncate">{database.name}</span>
              {database.isDefault && <span class="shrink-0 text-[11px] text-fg-muted">(Default database)</span>}
            </label>
          ))}
          {shownDatabases.length === 0 && <div class="px-3 py-1 text-fg-muted">No matches</div>}
        </div>
      )}
      <div class="shrink-0 border-t border-line px-3 py-1 text-[11px] text-fg-muted">
        Press Enter or click outside the list to apply
      </div>
    </div>
  );
}
