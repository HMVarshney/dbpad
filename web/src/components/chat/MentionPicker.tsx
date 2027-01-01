import { useEffect, useRef, useState } from "preact/hooks";
import {
  connectionsWithoutAccess, loadTableNames, mentionConnections, rankedMatches, searchTables, type ConnectionMatches, type TableMatch,
} from "../../state/chatMentionSearch";
import { highlightMatch } from "../explorer/format";
import { KindIcon } from "../explorer/KindIcon";

const SEARCH_DELAY_MS = 120;

export interface MentionSearch {
  /** undefined while the first answers are awaited. */
  connections: ConnectionMatches[] | undefined;
  matches: TableMatch[];
  failures: string[];
  loadNames: (connection: ConnectionMatches) => void;
  loadingProfileId: string;
}

/** Searches while the user types; `undefined` = no mention at the caret. */
export function useMentionSearch(query: string | undefined): MentionSearch {
  const [connections, setConnections] = useState<ConnectionMatches[] | undefined>(undefined);
  const [failures, setFailures] = useState<string[]>([]);
  const [loadingProfileId, setLoadingProfileId] = useState("");
  const [loadedCount, setLoadedCount] = useState(0);
  const loadingRef = useRef<AbortController | undefined>(undefined);

  useEffect(() => () => loadingRef.current?.abort(), []);
  useEffect(() => {
    if (!query) {
      setConnections(undefined);
      setFailures([]);
      return undefined;
    }
    const abortController = new AbortController();
    const timer = setTimeout(() => {
      const searched = mentionConnections();
      const answers = new Map<string, ConnectionMatches>();
      const failed: string[] = [];
      if (searched.length === 0) setConnections([]);
      // each connection shows up as it answers, so a slow one holds nobody up
      for (const profile of searched) {
        searchTables(profile, query, abortController.signal)
          .then((answer) => { answers.set(profile.id, answer); })
          .catch((searchError: unknown) => { failed.push(`${profile.name}: ${searchError instanceof Error ? searchError.message : String(searchError)}`); })
          .finally(() => {
            if (abortController.signal.aborted) return;
            setConnections(searched.flatMap((candidate) => answers.get(candidate.id) ?? []));
            setFailures([...failed]);
          });
      }
    }, SEARCH_DELAY_MS);
    return () => { clearTimeout(timer); abortController.abort(); };
  }, [query, loadedCount]);

  const loadNames = (connection: ConnectionMatches) => {
    if (loadingProfileId) return;
    const abortController = new AbortController();
    loadingRef.current = abortController;
    setLoadingProfileId(connection.profile.id);
    loadTableNames(connection.profile, abortController.signal)
      .then(() => setLoadedCount((count) => count + 1))
      .catch((loadError: unknown) => {
        if (!abortController.signal.aborted) setFailures([`${connection.profile.name}: ${loadError instanceof Error ? loadError.message : String(loadError)}`]);
      })
      .finally(() => { if (!abortController.signal.aborted) setLoadingProfileId(""); });
  };
  return { connections, matches: rankedMatches(connections ?? [], query ?? ""), failures, loadNames, loadingProfileId };
}

/** Which databases were searched: the ones selected in the sidebar. */
function databasesText({ searched, skippedDatabases, missingDatabases }: ConnectionMatches): string {
  if (searched.length === 0) return missingDatabases > 0 ? "only the databases already loaded" : "all databases";
  const shown = searched.slice(0, 4).join(", ");
  return `${shown}${searched.length > 4 ? ` and ${searched.length - 4} more` : ""}${skippedDatabases > 0 ? ` (${skippedDatabases} selected ones left out)` : ""}`;
}

export function MentionPicker({ query, search, highlighted, onPick, onKeepPartial }: {
  query: string; search: MentionSearch; highlighted: number; onPick: (match: TableMatch) => void; onKeepPartial: () => void;
}) {
  const highlightedRef = useRef<HTMLDivElement>(null);
  useEffect(() => highlightedRef.current?.scrollIntoView({ block: "nearest" }), [highlighted, search.matches.length]);
  const connectionNames = new Map(search.connections?.map((connection) => [connection.profile.id, connection.profile.name]));
  const missing = search.connections?.filter((connection) => connection.missingDatabases > 0) ?? [];
  const withoutAccess = connectionsWithoutAccess();
  const truncated = search.connections?.some((connection) => connection.truncated);
  return (
    // the text box keeps the focus
    <div
      class="popup absolute inset-x-2 bottom-full z-20 mb-1 max-h-[280px] overflow-y-auto p-1" data-testid="mention-picker"
      onMouseDown={(mouseEvent) => mouseEvent.preventDefault()}
    >
      {query === "" && <div class="px-2 py-1 text-fg-muted">Type part of a table's name</div>}
      {query !== "" && search.connections === undefined && search.failures.length === 0 && <div class="px-2 py-1 text-fg-muted">Searching…</div>}
      <div role="listbox" id="mention-options" aria-label="Tables">
        {query !== "" && search.matches.map((match, matchIndex) => {
          const { before, match: matched, after } = highlightMatch(match.hit.name, query);
          const place = [match.table.database, match.table.schema].filter((part) => part).join(".");
          const isHighlighted = matchIndex === highlighted;
          return (
            <div
              key={`${match.table.profileId}/${match.table.database}/${match.text}`} ref={isHighlighted ? highlightedRef : undefined} role="option" id={`mention-option-${matchIndex}`}
              aria-selected={isHighlighted} data-testid="mention-option" title={`${connectionNames.get(match.table.profileId)} · ${place}.${match.hit.name}`}
              class={`cursor-pointer rounded px-2 py-1 ${isHighlighted ? "bg-selection" : "hover:bg-bg-3"}`} onClick={() => onPick(match)}
            >
              <div class="flex min-w-0 items-center gap-1.5">
                <KindIcon kind={match.hit.kind} />
                <span class="truncate">{before}<b class="text-link">{matched}</b>{after}</span>
              </div>
              <div class="truncate pl-5 text-[12px] text-fg-muted">{connectionNames.get(match.table.profileId)} · {place}</div>
            </div>
          );
        })}
      </div>
      {query !== "" && search.matches.length > 1 && (
        <button type="button" class="btn w-full !whitespace-normal text-left text-fg-muted" data-testid="mention-keep" onClick={onKeepPartial}>
          Not sure which? Keep “#{query}” and let the AI choose{truncated ? " (there are more matches)" : ""}
        </button>
      )}
      {query !== "" && search.connections !== undefined && search.matches.length === 0 && missing.length === 0 && (
        <div class="px-2 py-1 text-fg-muted" data-testid="mention-none">No table name contains “{query}”</div>
      )}
      {query !== "" && missing.map((connection) => (
        <button
          key={connection.profile.id} type="button" class="btn w-full !whitespace-normal text-left text-link" data-testid="mention-load"
          disabled={search.loadingProfileId !== ""} onClick={() => search.loadNames(connection)}
        >
          {search.loadingProfileId === connection.profile.id
            ? `Loading the table names of ${connection.profile.name}…`
            : `Load the table names of ${connection.profile.name} (${connection.missingDatabases} ${connection.missingDatabases === 1 ? "database" : "databases"})`}
        </button>
      ))}
      {query !== "" && search.connections !== undefined && (
        <div class="space-y-0.5 px-2 py-1 text-[12px] text-fg-muted" data-testid="mention-searched">
          {search.connections.map((connection) => (
            <div key={connection.profile.id} class="break-words">
              Searched {connection.profile.name}: {databasesText(connection)}{connection.problem && `; ${connection.problem}`}
            </div>
          ))}
          {withoutAccess.length > 0 && <div class="break-words">Not searched, AI access is off: {withoutAccess.join(", ")}</div>}
        </div>
      )}
      {search.failures.map((failure) => <div key={failure} class="break-words px-2 py-1 text-[12px] text-danger" role="alert">{failure}</div>)}
    </div>
  );
}
