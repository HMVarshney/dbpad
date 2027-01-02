import { useState } from "preact/hooks";
import { saveFileDialog, startDataExport, writeFile } from "../api";
import { exportDataDialog, type ExportDataSource } from "../state/dumpDialogs";
import { isJobRunning, JOB_RUNNING_MESSAGE, trackJob } from "../state/jobs";
import { runtimeFor } from "../state/store";
import { writeClipboardText } from "./gridSelection";
import { EXPORT_FORMATS, extensionOf, serializeRows, type ExportFormat } from "./exportFormats";
import { CheckboxRow, Field, INPUT_CLASS, PRIMARY_BUTTON_CLASS } from "./formControls";
import { Modal } from "./Modal";

/** Export data: format and scope (rows the grid holds, or every row by re-running the SQL server-side). */
export function ExportDataDialog({ source }: { source: ExportDataSource }) {
  const [format, setFormat] = useState<ExportFormat>(source.initialFormat ?? "csv");
  const [scope, setScope] = useState<"loaded" | "all">("loaded");
  const [destination, setDestination] = useState<"file" | "clipboard">("file");
  const [nullAsBackslashN, setNullAsBackslashN] = useState(false);
  const [tableName, setTableName] = useState(source.tableName);
  const [busy, setBusy] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [savedMessage, setSavedMessage] = useState("");
  const tabRuntime = runtimeFor(source.tabId);

  const toClipboard = destination === "clipboard";
  const chooseDestination = (next: "file" | "clipboard") => {
    setDestination(next);
    if (next === "clipboard") setScope("loaded"); // "All rows" is a server-side job that writes a file
    setSavedMessage("");
  };

  const copyToClipboard = async () => {
    setErrorMessage("");
    setSavedMessage("");
    try {
      const text = serializeRows(source.columnNames, source.rows, { format, nullAsBackslashN, tableName, dialect: source.kind }).join("");
      await writeClipboardText(text);
      setSavedMessage(`Copied ${source.rows.length.toLocaleString()} rows (${text.length.toLocaleString()} characters) to the clipboard`);
    } catch (copyError) {
      setErrorMessage(copyError instanceof Error ? copyError.message : String(copyError));
    }
  };

  const start = async () => {
    if (toClipboard) { await copyToClipboard(); return; }
    setErrorMessage("");
    setSavedMessage("");
    if (scope === "all" && isJobRunning()) { setErrorMessage(JOB_RUNNING_MESSAGE); return; }
    if (scope === "all" && tabRuntime.runningQueryId.value !== null) { setErrorMessage("This tab is running a statement. Wait for it to finish first."); return; }
    setBusy(true);
    try {
      const outputPath = await saveFileDialog({
        title: "Export data", defaultName: `${source.baseName}.${extensionOf(format)}`,
        filters: [{ name: EXPORT_FORMATS.find((entry) => entry.format === format)?.label ?? "File", pattern: `*.${extensionOf(format)}` }],
      });
      if (!outputPath) { setBusy(false); return; }
      if (scope === "loaded") {
        const chunks = serializeRows(source.columnNames, source.rows, { format, nullAsBackslashN, tableName, dialect: source.kind });
        const written = await writeFile(outputPath, chunks);
        setSavedMessage(`Saved ${source.rows.length.toLocaleString()} rows (${written.bytes.toLocaleString()} bytes) to ${written.path}`);
        setBusy(false);
        return;
      }
      const started = await startDataExport({
        sessionId: source.tabId, profileId: source.profileId, database: source.database || undefined, sql: source.sql,
        format, nullAsBackslashN, tableName, outputPath,
      });
      exportDataDialog.value = null;
      // the tab's own session runs the export, so the tab shows as busy (its Cancel button cancels the job too)
      tabRuntime.runningQueryId.value = started.jobId;
      void trackJob(started.jobId, {
        title: `Export all rows → ${outputPath.split("/").pop()}`, kind: "export-data", singleTransaction: false, outputPath,
      }).finally(() => {
        if (tabRuntime.runningQueryId.peek() === started.jobId) tabRuntime.runningQueryId.value = null;
      });
    } catch (exportError) {
      setErrorMessage(exportError instanceof Error ? exportError.message : String(exportError));
      setBusy(false);
    }
  };

  return (
    <Modal title="Export data" onClose={() => { exportDataDialog.value = null; }}>
      <div class="flex flex-col gap-3" data-testid="export-data-dialog">
        <div class="flex gap-1" role="tablist" data-testid="export-destination">
          {(["file", "clipboard"] as const).map((entry) => (
            <button key={entry} role="tab" aria-selected={destination === entry} data-testid={`export-destination-${entry}`}
              class={destination === entry ? "btn-primary" : "btn-secondary"} onClick={() => chooseDestination(entry)}>
              {entry === "file" ? "Save to file" : "Copy result"}
            </button>
          ))}
        </div>
        <Field label="Format">
          <select class={INPUT_CLASS} data-testid="export-data-format" value={format} onChange={(changeEvent) => setFormat(changeEvent.currentTarget.value as ExportFormat)}>
            {EXPORT_FORMATS.map((entry) => <option key={entry.format} value={entry.format}>{entry.label}</option>)}
          </select>
        </Field>
        <div class="flex flex-col gap-1.5 rounded border border-line p-2">
          <label class="flex items-start gap-2">
            <input type="radio" name="export-scope" data-testid="export-scope-loaded" checked={scope === "loaded"} onChange={() => setScope("loaded")} />
            <span>Loaded rows <span class="text-fg-muted">({source.rows.length.toLocaleString()} in the grid{source.truncated ? ", row cap reached" : ""})</span></span>
          </label>
          <label class={`flex items-start gap-2 ${source.allRowsAllowed && !toClipboard ? "" : "opacity-50"}`}>
            <input type="radio" name="export-scope" data-testid="export-scope-all" disabled={!source.allRowsAllowed || toClipboard} checked={scope === "all"} onChange={() => setScope("all")} />
            <span>
              All rows <span class="text-fg-muted">— runs the query again without the row cap, on this tab's session (the tab is busy meanwhile)</span>
              {!source.allRowsAllowed && <span class="block text-fg-muted">Only available for read statements.</span>}
              {toClipboard && <span class="block text-fg-muted">Not available when copying to the clipboard.</span>}
            </span>
          </label>
        </div>
        {(format === "csv" || format === "tsv") && (
          <CheckboxRow label="Write NULL as \N (otherwise an empty field)" testId="export-null" checked={nullAsBackslashN} onChange={setNullAsBackslashN} />
        )}
        {format === "sql" && (
          <Field label="Table name in INSERT statements">
            <input class={INPUT_CLASS} data-testid="export-table-name" placeholder="exported" spellcheck={false} value={tableName} onInput={(inputEvent) => setTableName(inputEvent.currentTarget.value)} />
          </Field>
        )}
        {errorMessage && <div class="text-danger" data-testid="export-data-error">{errorMessage}</div>}
        {savedMessage && <div class="text-success" data-testid="export-data-saved">{savedMessage}</div>}
        <div class="flex justify-end gap-2">
          <button class="btn-secondary" onClick={() => { exportDataDialog.value = null; }}>{savedMessage ? "Close" : "Cancel"}</button>
          <button class={PRIMARY_BUTTON_CLASS} data-testid="export-data-start" disabled={busy} onClick={() => void start()}>{toClipboard ? "Copy to clipboard" : "Choose file and export…"}</button>
        </div>
      </div>
    </Modal>
  );
}
