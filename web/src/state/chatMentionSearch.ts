/**
 * Finds the tables of `#` mentions on the connections with AI access. ClickHouse is searched only in the names dbpad has
 * already saved: reading them from a server with very many tables is slow, so only the user starts that.
 */
import { searchObjects } from "../api";
import type { Profile, SearchHit } from "../types";
import { aiConnections } from "./chatConsole";
import {
  keptMentions, mentionedTable, mentionOfMatches, mentionText, partialNames, rankByName, type ChatMention, type MentionedTable,
} from "./chatMentions";
import { visibleDatabases } from "../components/explorer/databaseSelection";
import { currentIndexScope, databaseSelections, knownDatabaseInfos, loadDatabases } from "./explorer";
import { SEARCH_BUILD_POLL_MS } from "./explorerSearch";
import { activeTab, profiles } from "./store";

const TABLE_KINDS = ["table", "partitioned_table", "view", "materialized_view", "foreign_table", "dictionary"] as const;
const SEARCH_LIMIT = 20;
/** Each Postgres database needs a connection of its own. */
const MAX_POSTGRES_DATABASES = 12;
/** A question is not held up longer than this by a slow connection; the model can still look the table up. */
const RESOLVE_TIMEOUT_MS = 3000;

export interface TableMatch { table: MentionedTable; text: string; hit: SearchHit }

export interface ConnectionMatches {
  profile: Profile;
  matches: TableMatch[];
  truncated: boolean;
  /** Selected databases whose table names are not saved yet, so they were not searched. */
  missingDatabases: number;
  /** The databases searched; empty = all of them. */
  searched: string[];
  /** Selected databases left out because there are too many. */
  skippedDatabases: number;
  /** Databases that failed while others answered. */
  problem: string;
}

/** The connections searched, the one in the active tab first. */
export function mentionConnections(): Profile[] {
  const openProfileId = activeTab()?.profileId;
  return aiConnections(profiles.peek())
    .filter((profile) => profile.kind === "postgres" || profile.kind === "clickhouse")
    .sort((left, right) => Number(right.id === openProfileId) - Number(left.id === openProfileId));
}

/** The Postgres databases searched: the open one, then those selected in the sidebar. */
function postgresDatabases(profile: Profile): string[] {
  const openTab = activeTab();
  const openDatabase = openTab?.profileId === profile.id ? openTab.database : "";
  const selected = visibleDatabases(knownDatabaseInfos(profile.id), databaseSelections.peek()[profile.id]).map((database) => database.name);
  return [...new Set([openDatabase, ...(selected.length > 0 ? selected : [profile.database])])].filter((database) => database !== "");
}

export async function searchTables(profile: Profile, query: string, abortSignal: AbortSignal): Promise<ConnectionMatches> {
  const options = { kinds: TABLE_KINDS, limit: SEARCH_LIMIT, savedOnly: true };
  await loadDatabases(profile.id);
  if (profile.kind === "clickhouse") {
    const scope = currentIndexScope(profile.id);
    if (!scope || (!scope.all && scope.names.length === 0)) return { profile, matches: [], truncated: false, missingDatabases: 0, searched: [], skippedDatabases: 0, problem: "" };
    const result = await searchObjects(profile.id, query, undefined, scope, abortSignal, options);
    return {
      profile, truncated: result.truncated, missingDatabases: result.missingDatabases ?? 0, searched: scope.all ? [] : scope.names, skippedDatabases: 0, problem: "",
      matches: result.results.map((hit) => ({ hit, table: mentionedTable(profile.id, profile.kind, "", hit), text: mentionText(profile.kind, hit) })),
    };
  }
  // Postgres searches one database per session
  const databases = postgresDatabases(profile);
  const searched = databases.slice(0, MAX_POSTGRES_DATABASES);
  const answers = await Promise.allSettled(searched.map((database) => searchObjects(profile.id, query, database, undefined, abortSignal, options)));
  const failed = answers.flatMap((answer, index) => (answer.status === "rejected" ? [{ database: searched[index], reason: answer.reason as unknown }] : []));
  if (failed.length > 0 && failed.length === searched.length) throw failed[0].reason;
  return {
    profile, missingDatabases: 0, searched, skippedDatabases: databases.length - searched.length,
    problem: failed.length > 0 ? `${failed.map((failure) => failure.database).join(", ")} could not be searched` : "",
    truncated: answers.some((answer) => answer.status === "fulfilled" && answer.value.truncated),
    matches: answers.flatMap((answer, index) => (answer.status === "fulfilled"
      ? answer.value.results.map((hit) => ({ hit, table: mentionedTable(profile.id, profile.kind, searched[index], hit), text: mentionText(profile.kind, hit) }))
      : [])),
  };
}

/** The matches of every connection, best first. */
export function rankedMatches(connections: readonly ConnectionMatches[], query: string): TableMatch[] {
  return rankByName(connections.flatMap((connection) => connection.matches), query, (match) => match.hit.name);
}

/** Connections a mention cannot reach until the user turns on AI access. */
export function connectionsWithoutAccess(): string[] {
  return profiles.peek().filter((profile) => !profile.aiAccess && (profile.kind === "postgres" || profile.kind === "clickhouse")).map((profile) => profile.name);
}

/** The user asked for it: reads the table names of the connection's selected databases, once, and saves them. */
export async function loadTableNames(profile: Profile, abortSignal: AbortSignal): Promise<void> {
  const scope = currentIndexScope(profile.id);
  while (!abortSignal.aborted) {
    const result = await searchObjects(profile.id, "a", undefined, scope, abortSignal);
    if (result.indexState !== "building") {
      if (result.indexError) throw new Error(result.indexError);
      return;
    }
    await new Promise((resolve) => { setTimeout(resolve, SEARCH_BUILD_POLL_MS); });
  }
}

/** The mentions of a question about to be sent: the picked ones, and the matches of names typed in part. */
export async function resolveMentions(draft: string, picked: readonly ChatMention[]): Promise<ChatMention[]> {
  const kept = keptMentions(draft, picked);
  const names = partialNames(draft, kept);
  if (names.length === 0) return kept;
  const abortController = new AbortController();
  const timer = setTimeout(() => abortController.abort(), RESOLVE_TIMEOUT_MS);
  const timedOut = new Promise<undefined>((resolve) => { abortController.signal.addEventListener("abort", () => resolve(undefined)); });
  const connections = mentionConnections();
  const partial = await Promise.all(names.map(async (name) => {
    const found = await Promise.all(connections.map((profile) => (
      Promise.race([searchTables(profile, name, abortController.signal).catch(() => undefined), timedOut])
    )));
    const tables = rankedMatches(found.flatMap((connection) => connection ?? []), name).map((match) => match.table);
    return mentionOfMatches(name, tables, found.some((connection) => connection?.truncated));
  }));
  clearTimeout(timer);
  return [...kept, ...partial];
}
