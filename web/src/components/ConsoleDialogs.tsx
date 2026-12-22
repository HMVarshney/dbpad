import { useEffect, useRef, useState } from "preact/hooks";
import type { ConsoleInfo } from "../types";
import { consolePicker, renameConsoleDialog } from "../state/consoleDialogs";
import { consoleLists, loadConsoleList, renameConsoleById } from "../state/consoles";
import { openConsoleFromList } from "../state/explorer";
import { findProfile } from "../state/store";
import { Modal } from "./Modal";
import { formatAge } from "./explorer/format";

/** Filterable list of a connection's saved consoles ("Open console list…"). */
export function ConsolePicker() {
  const picker = consolePicker.value;
  if (!picker) return null;
  return <ConsolePickerBody key={picker.profileId} profileId={picker.profileId} />;
}

function ConsolePickerBody({ profileId }: { profileId: string }) {
  const [filterText, setFilterText] = useState("");
  useEffect(() => { void loadConsoleList(profileId); }, [profileId]);
  const close = () => { consolePicker.value = null; };
  const listState = consoleLists.value.get(profileId);
  const needle = filterText.trim().toLowerCase();
  const consoles = listState?.status === "loaded"
    ? listState.value.filter((savedConsole) => savedConsole.name.toLowerCase().includes(needle)) : [];
  return (
    <Modal title={`Consoles · ${findProfile(profileId)?.name ?? ""}`} onClose={close}>
      <input
        ref={(input) => input?.focus()} data-testid="console-filter"
        class="mb-2 w-full rounded border border-line bg-bg-0 px-2 py-1 text-fg" placeholder="Filter consoles"
        value={filterText} onInput={(inputEvent) => setFilterText(inputEvent.currentTarget.value)}
        onKeyDown={(keyboardEvent) => {
          if (keyboardEvent.key === "Enter" && consoles[0]) {
            void openConsoleFromList(profileId, consoles[0]);
            close();
          }
        }}
      />
      <div class="max-h-72 overflow-auto" data-testid="console-picker-list">
        {listState?.status === "error" && <div class="text-red-400">{listState.message}</div>}
        {listState?.status === "loaded" && consoles.length === 0 && <div class="text-fg-muted">No saved consoles</div>}
        {consoles.map((savedConsole) => (
          <button
            key={savedConsole.id} data-testid="console-picker-item"
            class="flex w-full items-center gap-2 rounded px-2 py-1 text-left hover:bg-bg-3"
            onClick={() => { void openConsoleFromList(profileId, savedConsole); close(); }}
          >
            <span class="truncate">{savedConsole.name}</span>
            {savedConsole.database && <span class="text-[11px] text-fg-muted">{savedConsole.database}</span>}
            <span class="ml-auto text-[11px] text-fg-muted">{formatAge(savedConsole.modifiedAt)}</span>
          </button>
        ))}
      </div>
    </Modal>
  );
}

/** Rename dialog (name field; invalid names are rejected inline). */
export function RenameConsoleDialog() {
  const request = renameConsoleDialog.value;
  if (!request) return null;
  return <RenameConsoleBody key={request.console.id} profileId={request.profileId} savedConsole={request.console} />;
}

function RenameConsoleBody({ profileId, savedConsole }: { profileId: string; savedConsole: ConsoleInfo }) {
  const [name, setName] = useState(savedConsole.name);
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  useEffect(() => { inputRef.current?.select(); }, []);
  const close = () => { renameConsoleDialog.value = null; };
  const submit = async () => {
    setBusy(true);
    const message = await renameConsoleById(profileId, savedConsole, name);
    setBusy(false);
    if (message) setProblem(message);
    else close();
  };
  return (
    <Modal title="Rename console" onClose={close}>
      <input
        ref={inputRef} data-testid="rename-input" autoFocus
        class="w-full rounded border border-line bg-bg-0 px-2 py-1 text-fg" value={name}
        onInput={(inputEvent) => { setName(inputEvent.currentTarget.value); setProblem(""); }}
        onKeyDown={(keyboardEvent) => { if (keyboardEvent.key === "Enter") void submit(); }}
      />
      {problem && <div class="mt-1 text-red-400" role="alert" data-testid="rename-error">{problem}</div>}
      <div class="mt-3 flex justify-end gap-2">
        <button class="btn" onClick={close}>Cancel</button>
        <button class="btn !bg-accent !px-3 !text-white" disabled={busy} data-testid="rename-confirm" onClick={() => void submit()}>Rename</button>
      </div>
    </Modal>
  );
}
