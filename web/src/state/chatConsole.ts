/** Which connection "Open in console" uses for a SQL block of an answer. Pure. */
import type { Kind, Profile } from "../types";
import type { AssistantPart } from "./chatTranscript";

export interface ConsoleTarget {
  profileId: string;
  /** "" = the connection's default database. */
  database: string;
}

export interface ConsoleTargetInput {
  /** The parts of the turn that holds the block. */
  parts: readonly AssistantPart[];
  /** The index of the text part that holds the block. */
  partIndex: number;
  profiles: readonly Profile[];
  activeTab: { profileId: string; database: string } | undefined;
}

/** The kinds whose console runs SQL (S3: DuckDB or dbpad's engine). A Redis console takes commands, so never that. */
const SQL_KINDS: readonly Kind[] = ["postgres", "clickhouse", "s3"];

export function acceptsSql(kind: Kind): boolean {
  return SQL_KINDS.includes(kind);
}

/** S3 tools without SQL which still say where SQL suggested after them belongs. */
const FILE_TOOLS: readonly string[] = ["list_files", "describe_file", "read_file"];

/** Connections the chat can use. */
export function aiConnections(profiles: readonly Profile[]): Profile[] {
  return profiles.filter((profile) => profile.aiAccess);
}

/** undefined = nothing says which connection, so the user picks. */
export function chooseConsoleTarget(input: ConsoleTargetInput): ConsoleTarget | undefined {
  for (let i = input.partIndex - 1; i >= 0; i--) {
    const part = input.parts[i];
    if (part.kind !== "tool" || (part.toolCall.sql === "" && !FILE_TOOLS.includes(part.toolCall.name))) continue;
    // tool calls name the connection only: a name two connections share says nothing
    // a console needs no AI access (it may have been turned off since); access only tells two same names apart
    let namedProfiles = input.profiles.filter((profile) => profile.name === part.toolCall.connection && acceptsSql(profile.kind));
    if (namedProfiles.length > 1) namedProfiles = aiConnections(namedProfiles);
    // an S3 console is always on the connection's own bucket and folder
    if (namedProfiles.length === 1) return { profileId: namedProfiles[0].id, database: namedProfiles[0].kind === "s3" ? "" : part.toolCall.database };
    break;
  }
  const activeProfile = input.profiles.find((profile) => profile.id === input.activeTab?.profileId);
  if (input.activeTab && activeProfile && acceptsSql(activeProfile.kind)) {
    return { profileId: activeProfile.id, database: input.activeTab.database };
  }
  return undefined;
}
