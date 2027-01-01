/** The wording of a tool call row. Pure. */
import type { ChatToolCall } from "../../state/chatTranscript";

const TOOL_LABELS: Record<string, string> = {
  run_query: "Run query",
  explain_query: "Explain query",
  list_connections: "List connections",
  list_databases: "List databases",
  list_tables: "List tables",
  describe_table: "Describe table",
  list_files: "List files",
  describe_file: "Describe file",
  read_file: "Read file",
  list_keys: "List keys",
  read_key: "Read key",
  search_history: "Search history",
};

/** What `rows` counts, singular and plural; tools not listed have no count. */
const COUNTED: Record<string, [string, string]> = {
  run_query: ["row", "rows"],
  read_key: ["row", "rows"],
  list_keys: ["key", "keys"],
  // folders are among them
  list_files: ["entry", "entries"],
  search_history: ["run", "runs"],
};

export function toolLabel(toolName: string): string {
  return TOOL_LABELS[toolName] ?? toolName;
}

export function outcomeOf(toolCall: Pick<ChatToolCall, "name" | "rows" | "error" | "durationMs">): string {
  const counted = toolCall.error ? undefined : COUNTED[toolCall.name];
  const parts = counted ? [`${toolCall.rows} ${toolCall.rows === 1 ? counted[0] : counted[1]}`] : [];
  parts.push(`${toolCall.durationMs} ms`);
  return parts.join(" · ");
}
