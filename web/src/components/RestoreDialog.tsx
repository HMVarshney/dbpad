import { useEffect, useState } from "preact/hooks";
import { fetchTools, inspectDump, openFileDialog, startRestore } from "../api";
import { restoreDialog, toolsDialog } from "../state/dumpDialogs";
import {
  confirmationSatisfied, DEFAULT_RESTORE_OPTIONS, FORMAT_LABELS, formatBytes, normalizeRestoreOptions, restoreBlockReason, restoreOptionNotes,
  restoreSummary, supportsJobs, usesPgRestore, type RestoreOptions,
} from "../state/dumpOptions";
import { databaseSelections, ensureDatabases, knownDatabaseInfos } from "../state/explorer";
import { isJobRunning, JOB_RUNNING_MESSAGE, trackJob } from "../state/jobs";
import { findProfile } from "../state/store";
import type { DumpInspection, ToolsResult } from "../types";
import { visibleDatabases } from "./explorer/databaseSelection";
import { CheckboxRow, DANGER_BUTTON_CLASS, Field, INPUT_CLASS, PRIMARY_BUTTON_CLASS, SummaryTable } from "./formControls";
import { Modal } from "./Modal";

const DUMP_FILTERS = [
  { name: "SQL and dump files", pattern: "*.sql;*.dump;*.backup;*.tar;*.pgdump" },
  { name: "All files", pattern: "*" },
];

/** Restore from dump: pick a file, see its detected format, choose the target database and options, review, start. */
export function RestoreDialog({ profileId, database }: { profileId: string; database: string }) {
  const profile = findProfile(profileId);
  const [filePath, setFilePath] = useState("");
  const [inspection, setInspection] = useState<DumpInspection | null>(null);
  const [fileError, setFileError] = useState("");
  const [targetDatabase, setTargetDatabase] = useState(database);
  const [options, setOptions] = useState<RestoreOptions>(DEFAULT_RESTORE_OPTIONS);
  const [reviewing, setReviewing] = useState(false);
  const [typedName, setTypedName] = useState("");
  const [starting, setStarting] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [tools, setTools] = useState<ToolsResult | null>(null);

  useEffect(() => {
    void ensureDatabases(profileId);
    void fetchTools().then(setTools).catch(() => setTools(null));
  }, [profileId]);

  if (!profile) return null;
  const selected = visibleDatabases(knownDatabaseInfos(profileId), databaseSelections.value[profileId]).map((info) => info.name);
  const databaseChoices = selected.includes(targetDatabase) ? selected : [targetDatabase, ...selected];
  const format = inspection?.format ?? "plain";
  const effectiveOptions = normalizeRestoreOptions(format, options);
  const blockReason = restoreBlockReason(profile, filePath, targetDatabase);
  // the connection itself forbids the restore (shown up front, before a file is chosen)
  const connectionBlockReason = restoreBlockReason(profile, "-", "-");
  const runnerMissing = tools !== null && (usesPgRestore(format) ? !tools.pgRestore : !tools.psql);
  const runnerName = usesPgRestore(format) ? "pg_restore" : "psql";
  const confirmed = confirmationSatisfied(profile, targetDatabase, typedName);

  const choose = async (directory: boolean) => {
    const path = await openFileDialog(directory
      ? { title: "Choose a pg_dump directory archive", directory: true }
      : { title: "Choose a dump file", filters: DUMP_FILTERS });
    if (!path) return;
    setFilePath(path);
    setInspection(null);
    setFileError("");
    try {
      setInspection(await inspectDump(path));
    } catch (inspectError) {
      setFileError(inspectError instanceof Error ? inspectError.message : String(inspectError));
    }
  };

  const start = async () => {
    if (isJobRunning()) { setErrorMessage(JOB_RUNNING_MESSAGE); return; }
    setStarting(true);
    setErrorMessage("");
    try {
      const started = await startRestore({
        profileId, database: targetDatabase, filePath, format, ...effectiveOptions,
        confirmDatabase: profile.prod ? typedName : undefined,
      });
      restoreDialog.value = null;
      void trackJob(started.jobId, {
        title: `Restore ${filePath.split("/").pop()} → ${profile.name} · ${targetDatabase}`, kind: "restore",
        singleTransaction: effectiveOptions.singleTransaction, refreshTarget: { profileId, database: targetDatabase }, warnings: started.warnings,
      });
    } catch (startError) {
      setErrorMessage(startError instanceof Error ? startError.message : String(startError));
      setStarting(false);
    }
  };

  const setOption = <Name extends keyof RestoreOptions>(name: Name, value: RestoreOptions[Name]) => setOptions((previous) => ({ ...previous, [name]: value }));
  const notes = restoreOptionNotes(format, effectiveOptions);

  return (
    <Modal title="Restore from dump" onClose={() => { restoreDialog.value = null; }} wide>
      <div class="flex flex-col gap-3" data-testid="restore-dialog">
        {connectionBlockReason && (
          <div class="rounded bg-danger/15 px-2 py-1.5 text-danger" data-testid="restore-blocked">{connectionBlockReason}</div>
        )}
        {!reviewing && (
          <>
            <Field label="Dump file">
              <div class="flex gap-2">
                <input class={INPUT_CLASS} readOnly value={filePath} placeholder="No file chosen" data-testid="restore-file" />
                <button class="btn-secondary" data-testid="restore-choose-file" onClick={() => void choose(false)}>Choose file…</button>
                <button class="btn-secondary" data-testid="restore-choose-folder" onClick={() => void choose(true)}>Folder…</button>
              </div>
            </Field>
            {inspection && (
              <div class="text-fg-muted" data-testid="restore-format">
                Detected: <span class="text-fg">{FORMAT_LABELS[inspection.format]}</span> · {formatBytes(inspection.sizeBytes)}
              </div>
            )}
            {fileError && <div class="text-danger" data-testid="restore-file-error">{fileError}</div>}
            {runnerMissing && (
              <div class="text-danger" data-testid="restore-tool-missing">
                {runnerName} was not found.{" "}
                <button class="text-link underline" onClick={() => { toolsDialog.value = true; }}>Set the Postgres tools folder</button>
              </div>
            )}
            <Field label="Target database">
              <select class={INPUT_CLASS} data-testid="restore-target" value={targetDatabase} onChange={(changeEvent) => setTargetDatabase(changeEvent.currentTarget.value)}>
                {databaseChoices.map((name) => <option key={name} value={name}>{name}</option>)}
              </select>
            </Field>
            <div class="flex flex-col gap-1.5 rounded border border-line p-2">
              <CheckboxRow label="Single transaction (all or nothing)" testId="restore-single-tx" checked={options.singleTransaction} onChange={(checked) => setOption("singleTransaction", checked)} />
              <CheckboxRow label="Stop on first error" testId="restore-stop-on-error" checked={options.stopOnError || options.singleTransaction} disabled={options.singleTransaction} onChange={(checked) => setOption("stopOnError", checked)} />
              {usesPgRestore(format) && (
                <>
                  <CheckboxRow label="Skip owners (--no-owner)" testId="restore-no-owner" checked={options.noOwner} onChange={(checked) => setOption("noOwner", checked)} />
                  <CheckboxRow label="Skip privileges (--no-privileges)" testId="restore-no-privileges" checked={options.noPrivileges} onChange={(checked) => setOption("noPrivileges", checked)} />
                  <CheckboxRow label="Clean first: drop existing objects (--clean --if-exists) — destructive" testId="restore-clean" destructive checked={options.clean} onChange={(checked) => setOption("clean", checked)} />
                </>
              )}
              {supportsJobs(format) && (
                <label class="flex items-center gap-2">
                  Parallel jobs
                  <input
                    type="number" min={1} max={16} class="w-16 rounded border border-control bg-field px-1 py-0.5" data-testid="restore-jobs"
                    disabled={options.singleTransaction} value={effectiveOptions.jobs}
                    onInput={(inputEvent) => setOption("jobs", Math.max(1, Number(inputEvent.currentTarget.value) || 1))}
                  />
                  {options.singleTransaction && <span class="text-fg-muted">(not with a single transaction)</span>}
                </label>
              )}
            </div>
            <ul class="m-0 list-disc pl-5 text-fg-muted" data-testid="restore-notes">
              {notes.map((note) => <li key={note}>{note}</li>)}
            </ul>
          </>
        )}
        {reviewing && (
          <>
            <SummaryTable testId="restore-summary" lines={restoreSummary({
              filePath, sizeBytes: inspection?.sizeBytes ?? 0, format, connectionName: profile.name, database: targetDatabase, options: effectiveOptions,
            })} />
            {profile.prod && (
              <Field label={`This is a prod connection. Type the database name (${targetDatabase}) to confirm.`}>
                <input
                  class={INPUT_CLASS} data-testid="restore-confirm-input" autoFocus spellcheck={false} value={typedName}
                  onInput={(inputEvent) => setTypedName(inputEvent.currentTarget.value)}
                />
              </Field>
            )}
          </>
        )}
        {errorMessage && <div class="text-danger" data-testid="restore-error">{errorMessage}</div>}
        <div class="flex justify-end gap-2">
          <button class="btn-secondary" onClick={() => { if (reviewing) setReviewing(false); else restoreDialog.value = null; }}>{reviewing ? "Back" : "Cancel"}</button>
          {!reviewing ? (
            <button class={PRIMARY_BUTTON_CLASS} data-testid="restore-review" disabled={blockReason !== null || inspection === null || runnerMissing} onClick={() => setReviewing(true)}>
              Review…
            </button>
          ) : (
            <button
              class={effectiveOptions.clean ? DANGER_BUTTON_CLASS : PRIMARY_BUTTON_CLASS} data-testid="restore-start"
              disabled={starting || !confirmed || blockReason !== null} onClick={() => void start()}
            >
              Start restore
            </button>
          )}
        </div>
      </div>
    </Modal>
  );
}
