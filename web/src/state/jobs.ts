import { signal } from "@preact/signals";
import { cancelJob, streamJobEvents } from "../api";
import type { JobEvent } from "../types";

/** The one background job panel (dump restore, pg_dump export, "All rows" export). Nothing refreshes automatically when it ends. */
export interface JobView {
  id: string;
  title: string;
  kind: "restore" | "export" | "export-data";
  state: "running" | "done" | "failed" | "cancelled";
  bytesDone: number;
  bytesTotal: number;
  rowsDone: number;
  logLines: string[];
  errorLines: number;
  warnings: string[];
  /** Restore with a single transaction: cancel / failure rolls everything back (said in the UI). */
  singleTransaction: boolean;
  /** Restore: the database whose explorer listing the "Refresh database" button re-reads. */
  refreshTarget?: { profileId: string; database: string };
  outputPath?: string;
  cancelRequested: boolean;
  result?: Extract<JobEvent, { type: "done" }>;
}

export const currentJob = signal<JobView | null>(null);

const LOG_TAIL_LIMIT = 500;

export function isJobRunning(): boolean {
  return currentJob.value?.state === "running";
}

/** One job at a time: a second start is refused with this text. */
export const JOB_RUNNING_MESSAGE = "Another dump or export job is still running. Wait for it to finish or cancel it first.";

function applyEvent(view: JobView, jobEvent: JobEvent): JobView {
  switch (jobEvent.type) {
    case "progress":
      return { ...view, bytesDone: jobEvent.bytesDone, bytesTotal: jobEvent.bytesTotal, rowsDone: jobEvent.rowsDone };
    case "log":
      return { ...view, logLines: [...view.logLines, ...jobEvent.lines].slice(-LOG_TAIL_LIMIT), errorLines: jobEvent.errorLines };
    case "done": {
      let state: JobView["state"] = "done";
      if (jobEvent.cancelled) state = "cancelled";
      else if (jobEvent.exitCode !== 0 || jobEvent.message !== "") state = "failed";
      return { ...view, state, result: jobEvent };
    }
  }
}

/** Shows the job in the panel and follows its event stream until it is done. */
export async function trackJob(
  jobId: string, details: Pick<JobView, "title" | "kind" | "singleTransaction" | "refreshTarget" | "outputPath"> & { warnings?: string[] },
): Promise<void> {
  currentJob.value = {
    id: jobId, bytesDone: 0, bytesTotal: 0, rowsDone: 0, logLines: [], errorLines: 0, state: "running", cancelRequested: false,
    warnings: details.warnings ?? [], title: details.title, kind: details.kind, singleTransaction: details.singleTransaction,
    refreshTarget: details.refreshTarget, outputPath: details.outputPath,
  };
  try {
    await streamJobEvents(jobId, (jobEvent) => {
      const view = currentJob.peek();
      if (view?.id === jobId) currentJob.value = applyEvent(view, jobEvent);
    });
    const view = currentJob.peek();
    if (view?.id === jobId && view.state === "running") {
      currentJob.value = { ...view, state: "failed", logLines: [...view.logLines, "The progress stream closed before the job finished."] };
    }
  } catch (streamError) {
    const view = currentJob.peek();
    if (view?.id === jobId && view.state === "running") {
      const message = streamError instanceof Error ? streamError.message : String(streamError);
      currentJob.value = { ...view, state: "failed", logLines: [...view.logLines, `Lost the job: ${message}`] };
    }
  }
}

export async function cancelCurrentJob(): Promise<void> {
  const view = currentJob.peek();
  if (!view || view.state !== "running" || view.cancelRequested) return;
  currentJob.value = { ...view, cancelRequested: true };
  try {
    await cancelJob(view.id);
  } catch (cancelError) {
    const latest = currentJob.peek();
    if (latest?.id === view.id) {
      const message = cancelError instanceof Error ? cancelError.message : String(cancelError);
      currentJob.value = { ...latest, cancelRequested: false, logLines: [...latest.logLines, `Cancel failed: ${message}`] };
    }
  }
}

export function dismissJob(): void {
  if (!isJobRunning()) currentJob.value = null;
}
