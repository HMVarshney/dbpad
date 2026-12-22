import { useEffect, useRef, useState } from "preact/hooks";
import { ChevronDown } from "lucide-preact";
import { finishedCount, outcomeLine, reportTotals } from "../state/runReport";
import { MAX_PARALLEL_LIMIT, MIN_PARALLEL_LIMIT, runSettings, updateRunSettings, type RunSettings } from "../state/runSettings";
import { RUN_REPORT_VIEW, runtimeFor, type EditorTab } from "../state/store";

const PARALLEL_LIMIT_OPTIONS = Array.from(
  { length: MAX_PARALLEL_LIMIT - MIN_PARALLEL_LIMIT + 1 }, (_unused, offset) => MIN_PARALLEL_LIMIT + offset,
);
const SELECT_CLASS = "rounded border border-line bg-bg-0 px-1 py-0.5 text-fg disabled:opacity-40";

/** The ▾ beside "Run all": how batches run, and the last run's report. */
export function RunSettingsControl({ editorTab }: { editorTab: EditorTab }) {
  const [settingsOpen, setSettingsOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!settingsOpen) return undefined;
    const closeOnOutsidePointer = (pointerEvent: PointerEvent) => {
      if (!containerRef.current?.contains(pointerEvent.target as Node)) setSettingsOpen(false);
    };
    const closeOnEscape = (keyEvent: KeyboardEvent) => { if (keyEvent.key === "Escape") setSettingsOpen(false); };
    document.addEventListener("pointerdown", closeOnOutsidePointer);
    document.addEventListener("keydown", closeOnEscape);
    return () => {
      document.removeEventListener("pointerdown", closeOnOutsidePointer);
      document.removeEventListener("keydown", closeOnEscape);
    };
  }, [settingsOpen]);

  return (
    <div ref={containerRef} class="relative -ml-1 flex items-center">
      <button
        class="btn !px-1" aria-label="Run settings" title="Run settings" data-testid="run-settings-button"
        onClick={() => setSettingsOpen(!settingsOpen)}
      >
        <ChevronDown size={12} />
      </button>
      {settingsOpen && <RunSettingsPopover editorTab={editorTab} onClose={() => setSettingsOpen(false)} />}
    </div>
  );
}

function RunSettingsPopover({ editorTab, onClose }: { editorTab: EditorTab; onClose: () => void }) {
  const settings = runSettings.value;
  const tabRuntime = runtimeFor(editorTab.id);
  const report = tabRuntime.runReport.value;
  const totals = report && reportTotals(report.entries);
  const isParallel = settings.execution === "parallel";

  const openReport = () => {
    tabRuntime.userPickedView = true;
    tabRuntime.runReportHidden.value = false;
    tabRuntime.runReportAttention.value = false;
    tabRuntime.activeResultId.value = RUN_REPORT_VIEW;
    onClose();
  };

  return (
    <div
      class="absolute left-0 top-full z-50 mt-1 flex w-72 flex-col gap-2 rounded border border-line bg-bg-1 p-2 shadow-lg"
      data-testid="run-settings"
    >
      <label class="flex items-center justify-between gap-2 text-fg-muted">
        Execution
        <select
          data-testid="run-execution" class={SELECT_CLASS} value={settings.execution}
          onChange={(changeEvent) => updateRunSettings({ execution: changeEvent.currentTarget.value as RunSettings["execution"] })}
        >
          <option value="sequential">One at a time</option>
          <option value="parallel">In parallel</option>
        </select>
      </label>
      <label class="flex items-center justify-end gap-2 text-fg-muted">
        At most
        <select
          data-testid="run-parallel-limit" class={SELECT_CLASS} value={settings.parallelLimit} disabled={!isParallel}
          onChange={(changeEvent) => updateRunSettings({ parallelLimit: Number(changeEvent.currentTarget.value) })}
        >
          {PARALLEL_LIMIT_OPTIONS.map((parallelLimit) => <option key={parallelLimit} value={parallelLimit}>{parallelLimit}</option>)}
        </select>
        at once
      </label>
      {isParallel && (
        <p class="m-0 text-[11px] leading-snug text-fg-muted" data-testid="run-parallel-help">
          Each statement runs on its own connection: no shared transaction, SET values or temp tables, and no guaranteed order.
        </p>
      )}
      <label class="flex items-center justify-between gap-2 text-fg-muted">
        If a statement fails
        <select
          data-testid="run-on-failure" class={SELECT_CLASS} value={settings.onFailure}
          onChange={(changeEvent) => updateRunSettings({ onFailure: changeEvent.currentTarget.value as RunSettings["onFailure"] })}
        >
          <option value="stop">Stop</option>
          <option value="skip">Skip it and continue</option>
        </select>
      </label>
      <label class="flex items-center gap-2 text-fg-muted">
        <input
          type="checkbox" data-testid="run-show-report" checked={settings.showReport}
          onChange={(changeEvent) => updateRunSettings({ showReport: changeEvent.currentTarget.checked })}
        />
        Show report when a run finishes
      </label>
      <div class="flex items-center justify-between gap-2 border-t border-line pt-2 text-fg-muted" data-testid="run-last-report">
        <span>
          Last report:{" "}
          <span class="text-fg">
            {!report || !totals ? "No runs yet in this tab"
              : report.finished ? outcomeLine(totals) : `running, ${finishedCount(totals)} of ${totals.total}`}
          </span>
        </span>
        {report && <button class="btn shrink-0" data-testid="run-open-report" onClick={openReport}>Open report</button>}
      </div>
    </div>
  );
}
