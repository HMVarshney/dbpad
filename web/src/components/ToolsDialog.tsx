import { useEffect, useState } from "preact/hooks";
import { fetchTools, openFileDialog, saveSettings } from "../api";
import { toolsDialog } from "../state/dumpDialogs";
import type { ToolsResult } from "../types";
import { INPUT_CLASS, PRIMARY_BUTTON_CLASS } from "./formControls";
import { Modal } from "./Modal";
import { postgresToolsExample, postgresToolsPlaces, thisComputer } from "../platform";

const PROGRAMS: { key: "psql" | "pgRestore" | "pgDump"; label: string }[] = [
  { key: "psql", label: "psql" }, { key: "pgRestore", label: "pg_restore" }, { key: "pgDump", label: "pg_dump" },
];

/** Settings: the folder with psql / pg_restore / pg_dump (empty = find them automatically, newest version first). */
export function ToolsDialog() {
  const [tools, setTools] = useState<ToolsResult | null>(null);
  const [binDir, setBinDir] = useState("");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const reload = async () => {
    const found = await fetchTools();
    setTools(found);
    setBinDir(found.binDir ?? "");
  };
  useEffect(() => { void reload().catch((error: Error) => setMessage(error.message)); }, []);
  const save = async (directory: string) => {
    setBusy(true);
    setMessage("");
    try {
      await saveSettings(directory);
      await reload();
    } catch (error) {
      setMessage(error instanceof Error ? error.message : String(error));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal title="Postgres tools" onClose={() => { toolsDialog.value = false; }} wide>
      <div class="flex flex-col gap-3" data-testid="tools-dialog">
        <p class="m-0 text-fg-muted">
          dbpad runs the real psql, pg_restore and pg_dump programs. Without a folder set here it picks the newest version it finds
          ({postgresToolsPlaces}).
        </p>
        <div class="flex flex-col gap-1">
          {PROGRAMS.map((program) => {
            const tool = tools?.[program.key];
            return (
              <div class="flex gap-2" key={program.key} data-testid={`tool-${program.key}`}>
                <span class="w-20 text-fg-muted">{program.label}</span>
                {tool ? <span class="break-all">{tool.version} <span class="text-fg-muted">{tool.path}</span></span>
                  : <span class="text-danger">not found</span>}
              </div>
            );
          })}
        </div>
        <div class="flex flex-col gap-1">
          <span class="text-fg-muted">Binaries folder (optional)</span>
          <div class="flex gap-2">
            <input
              class={INPUT_CLASS} data-testid="tools-bin-dir" value={binDir} placeholder={postgresToolsExample} spellcheck={false}
              onInput={(inputEvent) => setBinDir(inputEvent.currentTarget.value)}
            />
            <button
              class="btn-secondary" disabled={busy}
              onClick={() => { void openFileDialog({ title: "Folder with psql, pg_restore and pg_dump", directory: true }).then((path) => { if (path) setBinDir(path); }); }}
            >
              Browse…
            </button>
            <button class={PRIMARY_BUTTON_CLASS} data-testid="tools-save" disabled={busy} onClick={() => void save(binDir.trim())}>Save</button>
          </div>
        </div>
        {(tools?.candidates?.length ?? 0) > 0 && (
          <div class="flex flex-col gap-1">
            <span class="text-fg-muted">Found on {thisComputer}</span>
            {tools?.candidates?.map((candidate) => (
              <button
                key={candidate.directory} class="btn !justify-between !bg-bg-1 text-left" disabled={busy} data-testid="tools-candidate"
                onClick={() => void save(candidate.directory)}
              >
                <span class="break-all">{candidate.directory}</span>
                <span class="text-fg-muted">{candidate.pgDump ?? candidate.psql ?? ""}</span>
              </button>
            ))}
          </div>
        )}
        {message && <div class="text-danger" data-testid="tools-error">{message}</div>}
      </div>
    </Modal>
  );
}
