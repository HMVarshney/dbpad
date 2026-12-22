import { useEffect, useState } from "preact/hooks";
import { fetchTools, saveFileDialog, startDumpExport } from "../api";
import { exportDumpDialog, toolsDialog } from "../state/dumpDialogs";
import {
  buildExportRequest, DEFAULT_EXPORT_OPTIONS, defaultDumpFileName, exportScopeProblem, exportSummary, parseTableList, type ExportDumpOptions, type ExportScope,
} from "../state/dumpOptions";
import { isJobRunning, JOB_RUNNING_MESSAGE, trackJob } from "../state/jobs";
import { findProfile } from "../state/store";
import type { ToolsResult } from "../types";
import { CheckboxRow, Field, INPUT_CLASS, PRIMARY_BUTTON_CLASS } from "./formControls";
import { Modal } from "./Modal";

/** Export with pg_dump: scope (pre-filled from where it was opened), content, format, options; the file comes from the save dialog. */
export function ExportDumpDialog({ profileId, database, scope: initialScope }: { profileId: string; database: string; scope: ExportScope }) {
  const profile = findProfile(profileId);
  const [scopeKind, setScopeKind] = useState<ExportScope["kind"]>(initialScope.kind);
  const [schemaText, setSchemaText] = useState(initialScope.kind === "schema" ? initialScope.schema : "public");
  const [tablesText, setTablesText] = useState(initialScope.kind === "tables" ? initialScope.tables.map((table) => `${table.schema}.${table.name}`).join("\n") : "");
  const [options, setOptions] = useState<ExportDumpOptions>(DEFAULT_EXPORT_OPTIONS);
  const [errorMessage, setErrorMessage] = useState("");
  const [starting, setStarting] = useState(false);
  const [tools, setTools] = useState<ToolsResult | null>(null);
  useEffect(() => { void fetchTools().then(setTools).catch(() => setTools(null)); }, []);
  if (!profile) return null;

  const scope: ExportScope = scopeKind === "database" ? { kind: "database" }
    : scopeKind === "schema" ? { kind: "schema", schema: schemaText } : { kind: "tables", tables: parseTableList(tablesText) };
  const scopeProblem = exportScopeProblem(scope);
  const setOption = <Name extends keyof ExportDumpOptions>(name: Name, value: ExportDumpOptions[Name]) => setOptions((previous) => ({ ...previous, [name]: value }));

  const start = async () => {
    if (isJobRunning()) { setErrorMessage(JOB_RUNNING_MESSAGE); return; }
    setErrorMessage("");
    setStarting(true);
    try {
      const outputPath = await saveFileDialog({
        title: "Export with pg_dump", defaultName: defaultDumpFileName(database, options.format),
        filters: options.format === "plain" ? [{ name: "SQL", pattern: "*.sql" }] : [{ name: "Postgres custom dump", pattern: "*.dump" }],
      });
      if (!outputPath) { setStarting(false); return; }
      const started = await startDumpExport(buildExportRequest({ profileId, database, scope, options, outputPath }));
      exportDumpDialog.value = null;
      void trackJob(started.jobId, {
        title: exportSummary({ connectionName: profile.name, database, scope, options, outputPath })[0].value + ` → ${outputPath.split("/").pop()}`,
        kind: "export", singleTransaction: false, outputPath,
      });
    } catch (startError) {
      setErrorMessage(startError instanceof Error ? startError.message : String(startError));
      setStarting(false);
    }
  };

  return (
    <Modal title="Export with pg_dump" onClose={() => { exportDumpDialog.value = null; }} wide>
      <div class="flex flex-col gap-3" data-testid="export-dump-dialog">
        <div class="text-fg-muted">{profile.name} · {database}{tools?.pgDump ? ` · pg_dump ${tools.pgDump.version}` : ""}</div>
        {tools && !tools.pgDump && (
          <div class="text-danger" data-testid="export-tool-missing">
            pg_dump was not found. <button class="text-link underline" onClick={() => { toolsDialog.value = true; }}>Set the Postgres tools folder</button>
          </div>
        )}
        <Field label="Scope">
          <select class={INPUT_CLASS} data-testid="export-scope" value={scopeKind} onChange={(changeEvent) => setScopeKind(changeEvent.currentTarget.value as ExportScope["kind"])}>
            <option value="database">Whole database</option>
            <option value="schema">One schema</option>
            <option value="tables">Tables</option>
          </select>
        </Field>
        {scopeKind === "schema" && (
          <Field label="Schema">
            <input class={INPUT_CLASS} data-testid="export-schema" spellcheck={false} value={schemaText} onInput={(inputEvent) => setSchemaText(inputEvent.currentTarget.value)} />
          </Field>
        )}
        {scopeKind === "tables" && (
          <Field label="Tables (schema.table, one per line)">
            <textarea class={`${INPUT_CLASS} h-20 font-mono`} data-testid="export-tables" spellcheck={false} value={tablesText} onInput={(inputEvent) => setTablesText(inputEvent.currentTarget.value)} />
          </Field>
        )}
        <div class="grid grid-cols-2 gap-3">
          <Field label="Content">
            <select class={INPUT_CLASS} data-testid="export-content" value={options.content} onChange={(changeEvent) => setOption("content", changeEvent.currentTarget.value as ExportDumpOptions["content"])}>
              <option value="all">Schema and data</option>
              <option value="schema">Schema only</option>
              <option value="data">Data only</option>
            </select>
          </Field>
          <Field label="Format">
            <select class={INPUT_CLASS} data-testid="export-format" value={options.format} onChange={(changeEvent) => setOption("format", changeEvent.currentTarget.value as ExportDumpOptions["format"])}>
              <option value="plain">Plain SQL (.sql)</option>
              <option value="custom">Custom archive (.dump)</option>
            </select>
          </Field>
        </div>
        <div class="flex flex-col gap-1.5 rounded border border-line p-2">
          <CheckboxRow label="No owner (--no-owner)" testId="export-no-owner" checked={options.noOwner} onChange={(checked) => setOption("noOwner", checked)} />
          <CheckboxRow label="No privileges (--no-privileges)" testId="export-no-privileges" checked={options.noPrivileges} onChange={(checked) => setOption("noPrivileges", checked)} />
          <CheckboxRow label="Use INSERT statements instead of COPY (--inserts)" testId="export-inserts" checked={options.inserts} onChange={(checked) => setOption("inserts", checked)} />
          <CheckboxRow label="Add DROP statements (--clean --if-exists)" testId="export-clean" checked={options.clean} onChange={(checked) => setOption("clean", checked)} />
        </div>
        {scopeProblem && <div class="text-fg-muted">{scopeProblem}</div>}
        {errorMessage && <div class="text-danger" data-testid="export-error">{errorMessage}</div>}
        <div class="flex justify-end gap-2">
          <button class="btn-secondary" onClick={() => { exportDumpDialog.value = null; }}>Cancel</button>
          <button class={PRIMARY_BUTTON_CLASS} data-testid="export-start" disabled={starting || scopeProblem !== null || (tools !== null && !tools.pgDump)} onClick={() => void start()}>
            Choose file and export…
          </button>
        </div>
      </div>
    </Modal>
  );
}
