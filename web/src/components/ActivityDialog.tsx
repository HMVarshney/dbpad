import { useEffect, useRef, useState } from "preact/hooks";
import { RefreshCw } from "lucide-preact";
import { ApiError, cancelActivity, fetchActivity } from "../api";
import { activityDialog } from "../state/dumpDialogs";
import { confirmDialog } from "../state/dialogs";
import { findProfile } from "../state/store";
import type { ActivityEntry } from "../types";
import { Modal } from "./Modal";

const AUTO_REFRESH_MILLIS = 5000;
const QUERY_PREVIEW_LENGTH = 160;

export function formatDuration(durationMs: number): string {
  if (durationMs < 1000) return `${durationMs} ms`;
  const totalSeconds = Math.floor(durationMs / 1000);
  if (totalSeconds < 60) return `${(durationMs / 1000).toFixed(1)} s`;
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  return hours > 0 ? `${hours}h ${minutes}m` : `${minutes}m ${seconds}s`;
}

function formatBytes(byteCount: number): string {
  if (byteCount < 1024 * 1024) return `${Math.round(byteCount / 1024)} KiB`;
  if (byteCount < 1024 * 1024 * 1024) return `${(byteCount / 1024 / 1024).toFixed(0)} MiB`;
  return `${(byteCount / 1024 / 1024 / 1024).toFixed(1)} GiB`;
}

function oneLine(sqlText: string): string {
  const flattened = sqlText.replace(/\s+/g, " ").trim();
  return flattened.length > QUERY_PREVIEW_LENGTH ? `${flattened.slice(0, QUERY_PREVIEW_LENGTH)}…` : flattened;
}

/**
 * "Running queries" of one connection: the other sessions' statements on the server (Postgres: pg_stat_activity,
 * ClickHouse: system.processes) with a Cancel button each. Only the connection's own database user's statements are listed. Refreshes only when asked, or every 5 s while the
 * "Auto-refresh" box is ticked (off by default; nothing here runs after the dialog closes).
 */
export function ActivityDialog({ profileId }: { profileId: string }) {
  const profile = findProfile(profileId);
  const [entries, setEntries] = useState<ActivityEntry[] | null>(null);
  const [errorMessage, setErrorMessage] = useState("");
  const [isLoading, setIsLoading] = useState(false);
  const [autoRefresh, setAutoRefresh] = useState(false);
  const [cancellingId, setCancellingId] = useState<string | null>(null);
  const latestRequest = useRef(0);

  const load = async () => {
    const requestNumber = ++latestRequest.current;
    setIsLoading(true);
    try {
      const loadedEntries = await fetchActivity(profileId);
      if (requestNumber !== latestRequest.current) return;
      setEntries(loadedEntries);
      setErrorMessage("");
    } catch (error) {
      if (requestNumber !== latestRequest.current) return;
      setErrorMessage(error instanceof ApiError || error instanceof Error ? error.message : String(error));
    } finally {
      if (requestNumber === latestRequest.current) setIsLoading(false);
    }
  };

  useEffect(() => { void load(); return () => { latestRequest.current++; }; }, [profileId]);
  useEffect(() => {
    if (!autoRefresh) return undefined;
    const timerId = window.setInterval(() => void load(), AUTO_REFRESH_MILLIS);
    return () => window.clearInterval(timerId);
  }, [autoRefresh, profileId]);

  const cancel = async (entry: ActivityEntry) => {
    const confirmed = await confirmDialog({
      title: `Cancel this statement on ${profile?.name ?? "the server"}?`,
      message: `${entry.user}@${entry.database || "?"} · ${formatDuration(entry.durationMs)}\n\n${oneLine(entry.query) || "(no statement text)"}\n\n`
        + (profile?.kind === "postgres"
          ? "The statement is stopped; the session stays connected. If it was inside a transaction, that transaction is now aborted until its client rolls back."
          : "The statement is killed."),
      confirmLabel: "Cancel statement",
      destructive: true,
    });
    if (!confirmed) return;
    setCancellingId(entry.id);
    try {
      await cancelActivity(profileId, entry.id);
      setErrorMessage("");
    } catch (error) {
      setErrorMessage(error instanceof Error ? error.message : String(error));
    } finally {
      setCancellingId(null);
      void load();
    }
  };

  const isPostgres = profile?.kind === "postgres";
  return (
    <>
      <Modal title={`Running queries · ${profile?.name ?? profileId}`} onClose={() => { activityDialog.value = null; }} extraWide>
        <div class="flex flex-col gap-2" data-testid="activity-dialog">
          <div class="flex items-center gap-3">
            <button class="btn" disabled={isLoading} onClick={() => void load()} data-testid="activity-refresh">
              <RefreshCw size={13} class={isLoading ? "animate-spin" : ""} /> Refresh
            </button>
            <label class="flex items-center gap-1 text-fg-muted">
              <input type="checkbox" checked={autoRefresh} onChange={(changeEvent) => setAutoRefresh(changeEvent.currentTarget.checked)} />
              Auto-refresh (5 s)
            </label>
            <span class="ml-auto text-fg-muted">
              {entries ? `${entries.length} running` : ""}
              {!isPostgres && entries ? " · this server node only" : ""}
            </span>
          </div>
          {errorMessage && <div class="rounded border border-red-500/60 bg-bg-1 px-2 py-1 text-red-400" role="alert">{errorMessage}</div>}
          <div class="max-h-[60vh] overflow-auto rounded border border-line">
            <table class="w-full border-collapse text-left text-[12px]">
              <thead class="sticky top-0 bg-bg-1 text-fg-muted">
                <tr>
                  <th class="px-2 py-1 font-normal">{isPostgres ? "PID" : "Query id"}</th>
                  <th class="px-2 py-1 font-normal">User · database</th>
                  <th class="px-2 py-1 font-normal">State</th>
                  <th class="px-2 py-1 text-right font-normal">Time</th>
                  <th class="px-2 py-1 font-normal">Statement</th>
                  <th class="px-2 py-1" />
                </tr>
              </thead>
              <tbody>
                {entries?.map((entry) => (
                  <tr key={entry.id} class="border-t border-line align-top hover:bg-bg-3" data-testid="activity-row">
                    <td class="max-w-[120px] truncate px-2 py-1 font-mono" title={entry.id}>{entry.id}</td>
                    <td class="whitespace-nowrap px-2 py-1" title={[entry.application, entry.clientAddress].filter((part) => part).join(" · ")}>
                      {entry.user}{entry.database ? ` · ${entry.database}` : ""}
                    </td>
                    <td class="whitespace-nowrap px-2 py-1">
                      <span class={entry.state.startsWith("idle in transaction") ? "text-amber-300" : ""}>{entry.state}</span>
                      {entry.wait && <div class="text-fg-muted">{entry.wait}</div>}
                      {entry.blockedBy && entry.blockedBy.length > 0 && (
                        <div class="text-red-400" title="Waiting for these backend pids">blocked by {entry.blockedBy.join(", ")}</div>
                      )}
                    </td>
                    <td class="whitespace-nowrap px-2 py-1 text-right font-mono">
                      {formatDuration(entry.durationMs)}
                      {entry.memoryBytes ? <div class="text-fg-muted">{formatBytes(entry.memoryBytes)}</div> : null}
                    </td>
                    <td class="px-2 py-1 font-mono" title={entry.query}>
                      <div class="line-clamp-2 break-all">{oneLine(entry.query) || <span class="text-fg-muted">(no statement text)</span>}</div>
                    </td>
                    <td class="px-2 py-1 text-right">
                      <button
                        class="btn !text-red-400" data-testid="activity-cancel"
                        disabled={cancellingId !== null || entry.state.startsWith("idle in transaction")}
                        title={entry.state.startsWith("idle in transaction")
                          ? "Nothing is running in this session, so there is nothing to cancel. Its client has to COMMIT or ROLLBACK." : undefined}
                        onClick={() => void cancel(entry)}
                      >
                        {cancellingId === entry.id ? "Cancelling…" : "Cancel"}
                      </button>
                    </td>
                  </tr>
                ))}
                {entries && entries.length === 0 && (
                  <tr><td colSpan={6} class="px-2 py-4 text-center text-fg-muted">Nothing is running right now.</td></tr>
                )}
                {!entries && !errorMessage && (
                  <tr><td colSpan={6} class="px-2 py-4 text-center text-fg-muted">Loading…</td></tr>
                )}
              </tbody>
            </table>
          </div>
          <p class="m-0 text-fg-muted">
            {isPostgres
              ? "Your role's active statements and sessions idle inside a transaction (they hold locks). Cancel stops the statement; it never ends the session."
              : "Your user's statements from system.processes. Cancel kills the query."}
          </p>
        </div>
      </Modal>
    </>
  );
}
