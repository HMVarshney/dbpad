import { useState } from "preact/hooks";
import { CircleX, Lock } from "lucide-preact";
import { importConnections, importUrlsOpen } from "../state/profiles";
import { profiles } from "../state/store";
import { ENGINES } from "./EngineTile";
import { INPUT_CLASS } from "./formControls";
import { parseImportList } from "./importUrls";
import { Modal } from "./Modal";
import { passwordStoreName } from "../platform";

export function ImportUrlsDialog() {
  const [text, setText] = useState("");
  const [importing, setImporting] = useState(false);
  const [failures, setFailures] = useState<string[]>([]);
  const lines = parseImportList(text, profiles.value);
  const submissions = lines.flatMap((line) => line.submission ?? []);
  const close = () => { importUrlsOpen.value = false; };

  const runImport = async () => {
    setImporting(true);
    const failed = await importConnections(submissions);
    setImporting(false);
    if (failed.length === 0) close();
    else setFailures(failed);
  };

  return (
    <Modal title="Import connections from URLs" onClose={close} wide>
      <p class="m-0 mb-2 text-fg-muted">Paste one URL per line. Lines from a .env file (NAME=url) and URLs copied from TablePlus work too.</p>
      <textarea
        autoFocus autoCapitalize="off" autoCorrect="off" spellcheck={false} aria-label="Connection URLs" data-testid="import-text" rows={6}
        class={`${INPUT_CLASS} !h-auto resize-y whitespace-pre font-mono`} value={text} disabled={importing}
        placeholder={"postgres://user:password@host:5432/database\nclickhouse://user:password@host:9000/database\nredis://host:6379/0"}
        onInput={(inputEvent) => { setText(inputEvent.currentTarget.value); setFailures([]); }}
      />
      {lines.length > 0 && (
        <ul class="m-0 mt-3 flex max-h-56 list-none flex-col gap-1 overflow-y-auto p-0" data-testid="import-list">
          {lines.map((line, lineIndex) => {
            const engine = line.submission && ENGINES[line.submission.kind];
            return (
              <li key={lineIndex} class="flex items-center gap-2 rounded-md px-2 py-1.5">
                {engine
                  ? <span class={`flex h-6 w-6 shrink-0 items-center justify-center rounded-md ${engine.tone}`}><engine.icon size={14} /></span>
                  : <span class="flex h-6 w-6 shrink-0 items-center justify-center text-warning"><CircleX size={14} /></span>}
                <span class="truncate font-medium">{line.label}</span>
                {line.submission?.prod && (
                  <>
                    <span class="rounded bg-dangerSolid px-1 text-[10px] font-semibold uppercase text-white">prod</span>
                    <Lock size={11} class="shrink-0 text-fg-muted" aria-label="read-only" />
                  </>
                )}
                <span class={`ml-auto truncate text-[12px] ${line.problem ? "text-warning" : "text-fg-muted"}`}>{line.problem ?? line.submission?.host}</span>
              </li>
            );
          })}
        </ul>
      )}
      {failures.map((failure) => <p key={failure} class="m-0 mt-2 text-danger" role="alert">{failure}</p>)}
      <div class="mt-4 flex items-center justify-end gap-2">
        <span class="mr-auto text-[12px] text-fg-muted">Passwords go to your {passwordStoreName}. Production connections start read-only.</span>
        <button type="button" class="btn-secondary" onClick={close}>Cancel</button>
        <button type="button" class="btn-primary" data-testid="import-run" disabled={importing || submissions.length === 0} onClick={() => void runImport()}>
          {importing ? "Importing…" : submissions.length > 0 ? `Import ${submissions.length}` : "Import"}
        </button>
      </div>
    </Modal>
  );
}
