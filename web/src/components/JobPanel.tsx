import { useEffect, useRef } from "preact/hooks";
import { X } from "lucide-preact";
import { refreshNode } from "../state/explorer";
import { cancelCurrentJob, currentJob, dismissJob } from "../state/jobs";
import { formatBytes, progressPercent } from "../state/dumpOptions";
import type { JobView } from "../state/jobs";

function summaryOf(job: JobView): { text: string; tone: string } {
  const result = job.result;
  if (!result) return { text: "", tone: "" };
  const seconds = (result.durationMs / 1000).toFixed(1);
  if (job.state === "cancelled") {
    return {
      text: `Cancelled after ${seconds} s.${job.singleTransaction && job.kind === "restore" ? " The single transaction was rolled back: nothing was restored." : ""}`,
      tone: "text-yellow-400",
    };
  }
  if (job.state === "failed") {
    return {
      text: `Failed after ${seconds} s${result.errors > 0 ? ` · ${result.errors} error${result.errors === 1 ? "" : "s"}` : ""}. ${result.message}${
        result.rolledBack ? " The single transaction was rolled back: nothing was restored." : ""}`,
      tone: "text-red-400",
    };
  }
  if (job.kind === "export-data") return { text: `Done in ${seconds} s · ${job.rowsDone.toLocaleString()} rows written.`, tone: "text-green-400" };
  return {
    text: `Done in ${seconds} s${result.errors > 0 ? ` · finished with ${result.errors} error${result.errors === 1 ? "" : "s"} (see the log)` : ""}.`,
    tone: result.errors > 0 ? "text-yellow-400" : "text-green-400",
  };
}

/** The single background-job panel (bottom right): progress bar, live log tail, Cancel, final summary. */
export function JobPanel() {
  const job = currentJob.value;
  const logRef = useRef<HTMLPreElement>(null);
  useEffect(() => {
    if (logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight;
  }, [job?.logLines.length]);
  if (!job) return null;
  const isRunning = job.state === "running";
  const percent = progressPercent(job.bytesDone, job.bytesTotal);
  const progressText = job.kind === "export-data"
    ? `${job.rowsDone.toLocaleString()} rows`
    : job.bytesTotal > 0 ? `${formatBytes(job.bytesDone)} of ${formatBytes(job.bytesTotal)}` : formatBytes(job.bytesDone);
  const summary = summaryOf(job);
  return (
    <div
      class="fixed bottom-4 right-4 z-40 flex w-[440px] max-w-[92vw] flex-col gap-2 rounded border border-line bg-bg-2 p-3 shadow-xl"
      data-testid="job-panel" data-job-state={job.state}
    >
      <div class="flex items-center gap-2">
        <span class="min-w-0 flex-1 truncate font-medium" title={job.title}>{job.title}</span>
        <button class="btn !p-0.5" aria-label="Dismiss" disabled={isRunning} title={isRunning ? "Cancel the job first" : "Dismiss"} onClick={dismissJob}>
          <X size={14} />
        </button>
      </div>
      {job.warnings.map((warning) => (
        <div class="rounded bg-yellow-500/15 px-2 py-1 text-yellow-300" data-testid="job-warning">{warning}</div>
      ))}
      <div class="h-2 overflow-hidden rounded bg-bg-0" data-testid="job-progress-bar">
        <div
          class={`h-full ${job.state === "failed" ? "bg-red-500" : job.state === "cancelled" ? "bg-yellow-500" : "bg-accent"} ${
            isRunning && percent === null ? "w-full animate-pulse" : ""}`}
          style={percent === null ? undefined : { width: `${percent}%` }}
          data-testid="job-progress-fill"
        />
      </div>
      <div class="flex items-center justify-between text-fg-muted">
        <span data-testid="job-progress-text">{progressText}{percent !== null && ` · ${percent}%`}</span>
        <span data-testid="job-error-count">{job.errorLines > 0 ? `${job.errorLines} error line${job.errorLines === 1 ? "" : "s"}` : ""}</span>
      </div>
      <pre
        ref={logRef} data-testid="job-log"
        class="m-0 h-28 overflow-auto whitespace-pre-wrap break-all rounded bg-bg-0 p-2 font-mono text-[11px] text-fg-muted"
      >{job.logLines.length === 0 ? (isRunning ? "Waiting for output…" : "No output.") : job.logLines.slice(-200).join("\n")}</pre>
      {isRunning && job.singleTransaction && job.kind === "restore" && (
        <div class="text-fg-muted" data-testid="job-cancel-note">Cancelling rolls back the single transaction: nothing will be restored.</div>
      )}
      {!isRunning && <div class={summary.tone} data-testid="job-summary">{summary.text}</div>}
      <div class="flex justify-end gap-2">
        {isRunning && (
          <button class="btn !bg-bg-3" data-testid="job-cancel" disabled={job.cancelRequested} onClick={() => void cancelCurrentJob()}>
            {job.cancelRequested ? "Cancelling…" : "Cancel"}
          </button>
        )}
        {!isRunning && job.kind === "restore" && job.refreshTarget && (
          <button
            class="btn !bg-accent !text-white" data-testid="job-refresh-database"
            onClick={() => {
              const target = job.refreshTarget;
              if (target) void refreshNode({ key: "", depth: 0, type: "database", profileId: target.profileId, database: target.database, isDefault: false, expanded: false });
            }}
          >
            Refresh database
          </button>
        )}
      </div>
    </div>
  );
}
