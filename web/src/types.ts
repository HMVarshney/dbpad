import type { ReadOnlyCheck } from "./state/aiAccess";
/** Provider ids are opaque; `name` is what is shown. */
export interface ChatProviderStatus {
  id: string;
  name: string;
  /** The user set it up: saved a key, or turned on a provider that needs none. */
  hasKey: boolean;
  /** False for Claude Code, which runs on this computer with its own login. */
  usesKey: boolean;
}

export interface ChatStatus {
  providers: ChatProviderStatus[];
  /** With `model`, the default for the very first chat. */
  provider: string;
  model: string;
}

/** A model and who serves it; the two are always sent together. */
export interface ChatModelChoice {
  provider: string;
  model: string;
}

export interface ChatModel {
  id: string;
  displayName: string;
}

/** The models of one provider that has a key; `error` says why its list could not be read. */
export interface ChatProviderModels {
  id: string;
  name: string;
  models: ChatModel[];
  error: string;
}

/** A saved chat, without its turns. */
export interface ChatSummary {
  id: string;
  title: string;
  provider: string;
  model: string;
  updatedAt: string;
  running: boolean;
}

/** One finished turn as saved: the question and the stream's lines without "started", text deltas merged. */
export interface SavedChatTurn {
  text: string;
  events: ChatStreamEvent[];
}

export interface ChatMessageRequest {
  /** "" starts a new chat. */
  conversationId: string;
  text: string;
  /** Provider and model are stored on the chat. */
  provider: string;
  model: string;
  /** The active tab's connection, only a hint; "" without a tab. */
  profileId: string;
  database: string;
  mentions: { text: string; tables: { profileId: string; database: string; schema: string; name: string }[]; more: boolean }[];
}

/** One NDJSON line of `POST /api/chat/messages` (docs/api.md). */
export type ChatStreamEvent =
  | { type: "started"; conversationId: string; title?: string }
  | { type: "text"; text: string }
  | {
    type: "tool"; id: string; name: string; connection?: string; production?: boolean; database?: string;
    sql?: string; detail?: string;
  }
  | { type: "toolResult"; id: string; error?: string; rows?: number; incomplete?: string; durationMs?: number }
  | { type: "done"; notice?: string; contextTokens?: number }
  | { type: "error"; message: string; stopped?: boolean };

export type Kind = "postgres" | "clickhouse" | "redis" | "s3";
export type ConnectionEnvironment = "dev" | "local";
export type S3Engine = "" | "dbpad";

export interface Profile {
  id: string;
  name: string;
  kind: Kind;
  host: string;
  port: number;
  database: string;
  user: string;
  tls: boolean;
  protocol?: "http" | "native";
  /** S3 only: the bucket's region ("" = found on connect) and the named AWS profile ("" = the default login). */
  region?: string;
  awsProfile?: string;
  /** S3 only: "" = DuckDB runs the statements, "dbpad" = dbpad's own engine (experimental). */
  engine?: S3Engine;
  readOnly: boolean;
  prod: boolean;
  color?: string;
  /** Sidebar section for a non-prod connection; omitted on connections saved before sections existed (the host decides). */
  environment?: ConnectionEnvironment;
  origin: "shared" | "personal";
  hasPassword: boolean;
  /** What AI access connects as: a database or Redis ACL user without write rights; S3: a read-only access key ID. */
  readOnlyUser?: string;
  aiAccess: boolean;
  hasReadOnlyPassword: boolean;
}

/** Editable connection fields (the backend's ProfileInput). */
export interface ProfileInput {
  name: string;
  kind: Kind;
  host: string;
  port: number;
  database: string;
  user: string;
  /** What AI access connects as (see Profile.readOnlyUser). */
  readOnlyUser?: string;
  tls: boolean;
  protocol?: "http" | "native" | "";
  region?: string;
  awsProfile?: string;
  engine?: S3Engine;
  readOnly?: boolean;
  prod: boolean;
  color?: string;
  environment?: ConnectionEnvironment;
}

/** password: omitted = keep the saved one, "" = delete it, a value = replace it. */
export type ProfileSubmission = ProfileInput & { password?: string };
/** asReadOnlyUser: log in as `readOnlyUser`; `password` is then that user's. */
export type TestSubmission = ProfileSubmission & { id?: string; asReadOnlyUser?: boolean };

export type ConnectionTestResult =
  | { ok: true; serverVersion: string; latencyMs: number; warning?: string; readOnlyCheck?: ReadOnlyCheck }
  | { ok: false; message: string };

export interface Column {
  name: string;
  type: string;
  /** Postgres only; omitted for computed columns. Identify the source table column (pg_class OID, pg_attribute attnum). */
  sourceTableOid?: number;
  sourceColumnNumber?: number;
}

export interface QuerySummary {
  hasResultSet: boolean;
  rowsReturned: number;
  rowsAffected: number;
  truncated: boolean;
  durationMs: number;
  /** The session is inside an open transaction (also a failed one) after this statement. Postgres only. */
  inTransaction: boolean;
}

export interface Statement {
  text: string;
  start: number;
  end: number;
}

export interface HistoryEntry {
  id: number;
  profileId: string;
  database: string;
  statement: string;
  startedAt: string;
  durationMs: number;
  rowsReturned: number;
  rowsAffected: number;
  errorMessage: string;
  /** "ai" = run by an AI tool. */
  origin?: string;
}

export type CellValue = null | boolean | number | string | CellValue[] | { [key: string]: CellValue };

export interface RunRequest {
  sessionId: string;
  queryId: string;
  profileId: string;
  database?: string;
  sql: string;
  rowCap?: number;
  params?: Record<string, string>;
}

export interface QueryErrorEvent {
  message: string;
  cancelled: boolean;
  sessionReset: boolean;
  readOnlyBlocked: boolean;
  /** Absent when the error happened before reaching the session (e.g. a network failure). */
  inTransaction?: boolean;
}

export type StreamEvent =
  | { type: "columns"; columns: Column[] }
  | { type: "rows"; rows: CellValue[][] }
  | { type: "done"; summary: QuerySummary }
  | ({ type: "error" } & QueryErrorEvent);

export interface EditTarget {
  editable: boolean;
  /** Set when not editable. */
  reason?: string;
  schema?: string;
  table?: string;
  tableOid?: number;
  /** Primary key column names, in key order. */
  keyColumns?: string[];
  /** Result column index -> table column name. */
  columnNames?: Record<number, string>;
}

export interface RowChange {
  kind: "update" | "insert" | "delete";
  /** PK column -> ORIGINAL value (update, delete): exactly the PK columns. */
  key?: Record<string, unknown>;
  /** Table column -> new value (update needs >= 1; insert). */
  values?: Record<string, unknown>;
}

export interface EditRequest {
  sessionId: string;
  profileId: string;
  database?: string;
  columns: Column[];
  target?: EditTarget;
  changes?: RowChange[];
}

export interface EditResult {
  applied: number;
  inUserTransaction: boolean;
}

// ---------- object explorer (docs/api.md "Object explorer") ----------

export type ObjectKind =
  | "table" | "partitioned_table" | "partition" | "view" | "materialized_view" | "foreign_table" | "sequence"
  | "function" | "procedure" | "aggregate" | "trigger_function" | "type" | "dictionary";

export interface ReadEstimate { database: string; table: string; rows: number }

export interface DatabaseInfo { name: string; isDefault: boolean }

export interface SchemaSummary { name: string; comment?: string; counts?: Partial<Record<ObjectKind, number>> }

export interface SchemaObject {
  kind: ObjectKind;
  name: string;
  comment?: string;
  owner?: string;
  estimatedRows?: number;
  totalBytes?: number;
  engine?: string;
  parent?: string;
  parentSchema?: string;
  arguments?: string;
  returns?: string;
}

export interface SchemaNode {
  name: string;
  comment?: string;
  global?: true;
  objects: SchemaObject[];
}

export interface DatabasesResult { databases: DatabaseInfo[]; cachedAt?: string }
export interface SchemasResult { schemas: SchemaSummary[]; cachedAt?: string }
export interface ObjectsResult { schemas: SchemaNode[]; truncated: boolean; cachedAt?: string }

export interface SearchHit {
  database: string;
  schema: string;
  kind: ObjectKind;
  name: string;
  parent?: string;
  arguments?: string;
}

export interface SearchResult {
  results: SearchHit[];
  truncated: boolean;
  /** Only for a `savedOnly` search: requested databases whose names are not saved, so they were not searched. */
  missingDatabases?: number;
  indexState?: "ready" | "building" | "none";
  indexedAt?: string;
  progress?: { databasesDone: number; databasesTotal: number };
  indexError?: string;
}

export interface DescribedColumn {
  name: string;
  type: string;
  nullable: boolean;
  default?: string;
  defaultKind?: string;
  comment?: string;
  ordinal: number;
  isPrimaryKey: boolean;
  generated?: "stored" | "virtual";
  identity?: "always" | "by_default";
  isSortingKey?: boolean;
  isPartitionKey?: boolean;
}

/** How the server says a file opens; the UI keeps no list of file extensions. */
export type FileView = "table" | "text" | "image";

/** S3: a folder or a file of a listing; `path` is relative to the connection's folder. */
export interface FileEntry {
  name: string;
  path: string;
  folder: boolean;
  size: number;
  modifiedAt?: string;
  /** In cold storage (Glacier): cannot be read until restored in AWS. */
  archived?: boolean;
  /** Absent for folders and for types the server does not know. */
  view?: FileView;
}

export interface FilePage {
  entries: FileEntry[];
  nextToken?: string;
}

/** S3: one file's content for the preview. Text is capped at the first 1 MB. */
export interface FileContent {
  path: string;
  kind: "text" | "image";
  text?: string;
  mime?: string;
  base64?: string;
  /** The stored size in bytes (for a compressed file, smaller than its text). */
  size: number;
  truncated: boolean;
}

/** S3: the columns of a table file, or of the table files under a folder. */
export interface FileDescription {
  path: string;
  columns: DescribedColumn[];
  files: number;
  bytes: number;
  rows?: number;
}

export interface ObjectDescription {
  kind: ObjectKind;
  schema: string;
  name: string;
  comment?: string;
  columns: DescribedColumn[];
  indexes: { name: string; definition: string; unique: boolean; primary: boolean; backsConstraint: boolean }[];
  constraints: {
    name: string;
    type: "primary_key" | "foreign_key" | "unique" | "check" | "exclusion";
    definition: string;
    validated: boolean;
  }[];
  triggers: { name: string; definition: string; enabled: boolean }[];
  foreignKeys: {
    name: string; columns: string[]; referencedSchema: string; referencedTable: string;
    referencedColumns: string[]; onUpdate: string; onDelete: string;
  }[];
  engine?: {
    engine: string; partitionKey?: string; sortingKey?: string; primaryKey?: string; samplingKey?: string;
    ttl?: string; totalRows?: number; totalBytes?: number;
  };
}

export interface ObjectDefinition { sql: string; approximate: boolean }

/** Identifies one object for `/object` and `/definition`. */
export interface ObjectRef {
  database: string;
  schema: string;
  kind: ObjectKind;
  name: string;
  arguments?: string;
}

// ---------- foreign keys (docs/api.md "Foreign keys") ----------

export interface ForeignKeyColumn { name: string; number: number }

export interface ForeignKeyTable { schema: string; table: string; oid: number; columns: string[] }

export interface OutgoingForeignKey {
  constraintName: string;
  /** This table's columns of the key. */
  columns: ForeignKeyColumn[];
  target: ForeignKeyTable;
}

export interface IncomingForeignKey {
  constraintName: string;
  source: ForeignKeyTable;
  /** This table's referenced columns. */
  columns: ForeignKeyColumn[];
}

/** One statement running on the server (`GET /api/profiles/{id}/activity`). */
export interface ActivityEntry {
  /** Postgres: the backend pid; ClickHouse: the query id. */
  id: string;
  user: string;
  database: string;
  state: string;
  durationMs: number;
  query: string;
  wait?: string;
  blockedBy?: number[];
  application?: string;
  clientAddress?: string;
  readRows?: number;
  memoryBytes?: number;
}

export interface ForeignKeys { outgoing: OutgoingForeignKey[]; incoming: IncomingForeignKey[] }

// ---------- dump restore / export, jobs ----------

export interface ToolInfo { path: string; version: string; major: string }
export interface ToolCandidate { directory: string; psql?: string; pgRestore?: string; pgDump?: string }
export interface ToolsResult { psql?: ToolInfo; pgRestore?: ToolInfo; pgDump?: ToolInfo; binDir?: string; candidates?: ToolCandidate[] }

export type DumpFormat = "plain" | "custom" | "tar" | "directory";
export interface DumpInspection { format: DumpFormat; sizeBytes: number; directory: boolean }
export interface DialogFilter { name: string; pattern: string }

export interface RestoreRequest {
  profileId: string;
  database: string;
  filePath: string;
  format: DumpFormat;
  singleTransaction: boolean;
  stopOnError: boolean;
  noOwner: boolean;
  noPrivileges: boolean;
  clean: boolean;
  jobs: number;
  /** Required for prod profiles: the database name, typed by the user. */
  confirmDatabase?: string;
}

export interface ExportDumpRequest {
  profileId: string;
  database: string;
  schemas: string[];
  tables: { schema: string; name: string }[];
  content: "all" | "schema" | "data";
  format: "plain" | "custom";
  noOwner: boolean;
  noPrivileges: boolean;
  inserts: boolean;
  clean: boolean;
  outputPath: string;
}

export interface ExportDataRequest {
  sessionId: string;
  profileId: string;
  database?: string;
  sql: string;
  params?: Record<string, string>;
  format: string;
  nullAsBackslashN: boolean;
  tableName: string;
  outputPath: string;
}

export interface JobStartResult { jobId: string; warnings?: string[] }

export type JobEvent =
  | { type: "progress"; bytesDone: number; bytesTotal: number; rowsDone: number }
  | { type: "log"; lines: string[]; errorLines: number }
  | {
    type: "done"; exitCode: number; durationMs: number; errors: number; cancelled: boolean; rolledBack: boolean; message: string;
  };

/** A saved query console (a `.sql` file on disk, see docs/api.md). */
export interface ConsoleInfo {
  id: string;
  name: string;
  database: string;
  sizeBytes: number;
  /** RFC 3339 with nanoseconds: the file's modification time; sent back as `baseModifiedAt` to detect outside edits. */
  modifiedAt: string;
  lastOpenedAt: string;
}

export interface ConsoleDocument extends ConsoleInfo {
  text: string;
}

/** 409 of `PUT /api/consoles/{id}`: the file changed on disk since `baseModifiedAt`. */
export interface ConsoleConflict {
  text: string;
  modifiedAt: string;
}

// ---------- Redis (docs/api.md "Redis") ----------

/** Other module types pass through (e.g. "ReJSON-RL"). */
export type RedisType = "string" | "hash" | "list" | "set" | "zset" | "stream" | "none" | (string & {});

export interface RedisDatabase { index: number; keys: number; expires: number }
export interface RedisDatabasesResult { databases: RedisDatabase[]; count: number }

/** `ttlMs`: -1 = no expiry, -2 = gone. */
export interface RedisKeyInfo { key: string; type: RedisType; ttlMs: number }
export interface RedisKeyPage { keys: RedisKeyInfo[]; cursor: string; done: boolean }

export interface RedisKeyDetail {
  key: string;
  type: RedisType;
  ttlMs: number;
  length: number;
  memoryBytes?: number;
  encoding?: string;
}

export interface RedisValuePage {
  type: RedisType;
  columns: Column[];
  rows: CellValue[][];
  next?: string;
  truncated?: boolean;
}

export type RedisEdit =
  | { op: "set"; value: string }
  | { op: "hset"; field: string; value: string } | { op: "hdel"; field: string }
  | { op: "lset"; index: number; value: string } | { op: "rpush"; value: string }
  | { op: "sadd"; member: string } | { op: "srem"; member: string }
  | { op: "zadd"; member: string; score: number } | { op: "zrem"; member: string }
  | { op: "xdel"; id: string }
  | { op: "expire"; ttlMs: number } | { op: "persist" }
  | { op: "unlink" };

/** nil -> null, integers -> number, strings -> string, arrays -> array, maps -> `{ map }`, errors -> `{ error }`. */
export type RedisReply = null | number | string | RedisReply[] | { map: [RedisReply, RedisReply][] } | { error: string };

export interface RedisEditRequest {
  db: string;
  key: string;
  /** Must match the key's current type (409 otherwise); "" = the key must not exist. */
  keyType: RedisType;
  edits: RedisEdit[];
  confirmKey?: string;
}

export interface RedisCommandResult { reply: RedisReply; durationMs: number }

/** The persisted part of a Redis key tab (`EditorTab.redisKey`; the database index is `EditorTab.database`). */
export interface RedisKeySpec { key: string }
