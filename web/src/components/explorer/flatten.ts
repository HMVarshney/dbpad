import type {
  ConsoleInfo, DatabaseInfo, DatabasesResult, DescribedColumn, FileDescription, FileEntry, Kind, ObjectDescription, ObjectKind, ObjectsResult,
  RedisDatabasesResult, RedisKeyInfo, SchemaNode, SchemaObject, SchemasResult,
} from "../../types";
import { buildRedisKeyTree, defaultRedisDatabaseIndex, redisDatabaseEntries, type RedisFolder, type RedisKeyListing } from "./redisKeys";
import { isDescribable } from "./quoting";
import { visibleDatabases, type DatabaseSelection } from "./databaseSelection";

// ---------- loadable data ----------

export type Loadable<Value> =
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "loaded"; value: Value };

/** Read access to the explorer's fetched data; `undefined` = never requested. */
export interface ExplorerDataReader {
  databases(profileId: string): Loadable<DatabasesResult> | undefined;
  schemas(profileId: string, database: string): Loadable<SchemasResult> | undefined;
  /** ClickHouse passes `""` as the schema. */
  objects(profileId: string, database: string, schema: string): Loadable<ObjectsResult> | undefined;
  description(objectKey: string): Loadable<ObjectDescription> | undefined;
  /** The saved consoles of a connection (local files); omitted = no consoles group is shown. */
  consoles?(profileId: string): Loadable<ConsoleInfo[]> | undefined;
  /** Redis: the databases with keys (+ the key counts); kept apart from `databases` so no "N of M" picker appears. */
  redisDatabases?(profileId: string): Loadable<RedisDatabasesResult> | undefined;
  /** Redis: the keys of one database loaded so far (`databaseIndex` is the index as text). */
  redisKeys?(profileId: string, databaseIndex: string): Loadable<RedisKeyListing> | undefined;
  /** S3: the entries of one folder loaded so far (`folder` "" = the connection's folder). */
  files?(profileId: string, folder: string): Loadable<FileListing> | undefined;
  /** S3: the columns of a Parquet file. */
  fileDescription?(profileId: string, path: string): Loadable<FileDescription> | undefined;
}

/** A folder's entries so far; `nextToken` = there are more pages. */
export interface FileListing {
  entries: FileEntry[];
  nextToken?: string;
  more?: { status: "loading" } | { status: "error"; message: string };
}

export function isParquetFile(name: string): boolean {
  return /\.(parquet|parq|pq)$/i.test(name);
}

// ---------- node keys ----------

const KEY_SEPARATOR = "\u001f";
const joinKey = (...parts: string[]): string => parts.join(KEY_SEPARATOR);

export const connectionKey = (profileId: string): string => joinKey("c", profileId);
export const databaseKey = (profileId: string, database: string): string => joinKey("d", profileId, database);
export const schemaKey = (profileId: string, database: string, schema: string): string => joinKey("s", profileId, database, schema);
export const groupKey = (parentKey: string, groupId: string): string => joinKey("g", parentKey, groupId);
export const subgroupKey = (objectKeyValue: string, subgroupId: string): string => joinKey("sg", objectKeyValue, subgroupId);
export const columnKey = (objectKeyValue: string, columnName: string): string => joinKey("col", objectKeyValue, columnName);
export const detailKey = (parentKey: string, detailName: string): string => joinKey("det", parentKey, detailName);
export const consolesKey = (profileId: string): string => joinKey("cons", profileId);
/** Expanded-keys entry of the Consoles panel docked at the bottom of the sidebar. */
export const consolesRootKey = joinKey("cons-root");
export const consoleKey = (profileId: string, consoleId: string): string => joinKey("console", profileId, consoleId);
export const redisFolderKey = (profileId: string, databaseIndex: string, prefix: string): string => joinKey("rf", profileId, databaseIndex, prefix);
export const redisKeyNodeKey = (profileId: string, databaseIndex: string, key: string): string => joinKey("rk", profileId, databaseIndex, key);
export const redisMoreKey = (profileId: string, databaseIndex: string): string => joinKey("rmore", profileId, databaseIndex);
export const fileKey = (profileId: string, path: string): string => joinKey("file", profileId, path);
export const fileMoreKey = (profileId: string, folder: string): string => joinKey("fmore", profileId, folder);

export interface ObjectIdentity { kind: ObjectKind; name: string; arguments?: string }

export function objectKey(profileId: string, database: string, schema: string, identity: ObjectIdentity): string {
  return joinKey("o", profileId, database, schema, identity.kind, identity.name, identity.arguments ?? "");
}

// ---------- kind groups ----------

interface GroupDefinition { id: string; label: string; kinds: readonly ObjectKind[] }

const POSTGRES_GROUPS: readonly GroupDefinition[] = [
  { id: "tables", label: "Tables", kinds: ["table", "partitioned_table", "partition"] },
  { id: "views", label: "Views", kinds: ["view"] },
  { id: "materialized_views", label: "Materialized views", kinds: ["materialized_view"] },
  { id: "foreign_tables", label: "Foreign tables", kinds: ["foreign_table"] },
  { id: "sequences", label: "Sequences", kinds: ["sequence"] },
  { id: "functions", label: "Functions", kinds: ["function"] },
  { id: "procedures", label: "Procedures", kinds: ["procedure"] },
  { id: "aggregates", label: "Aggregates", kinds: ["aggregate"] },
  { id: "trigger_functions", label: "Trigger functions", kinds: ["trigger_function"] },
  { id: "types", label: "Types", kinds: ["type"] },
];

const CLICKHOUSE_GROUPS: readonly GroupDefinition[] = [
  { id: "tables", label: "Tables", kinds: ["table", "partitioned_table", "partition", "foreign_table"] },
  { id: "views", label: "Views", kinds: ["view"] },
  { id: "materialized_views", label: "Materialized views", kinds: ["materialized_view"] },
  { id: "dictionaries", label: "Dictionaries", kinds: ["dictionary"] },
];

export const GLOBAL_FUNCTIONS_GROUP_ID = "functions";

// ---------- rows ----------

export type ReloadTarget =
  | { type: "databases"; profileId: string }
  | { type: "schemas"; profileId: string; database: string }
  | { type: "consoles"; profileId: string }
  | { type: "allObjects"; profileId: string; database: string; schema: string }
  | { type: "objects"; profileId: string; database: string; schema: string }
  | { type: "description"; profileId: string; database: string; schema: string; object: SchemaObject }
  | { type: "redisDatabases"; profileId: string }
  | { type: "redisKeys"; profileId: string; database: string }
  | { type: "files"; profileId: string; folder: string }
  | { type: "fileDescription"; profileId: string; path: string };

export type ConnectionSectionId = "prod" | "dev" | "local";

export type ExplorerRow = { key: string; depth: number } & (
  /** Non-interactive header that splits the connection list into Prod, Dev and Local sections. */
  | { type: "section"; sectionId: ConnectionSectionId; label: string; count: number }
  | {
    type: "connection"; profileId: string; expandable: boolean; expanded: boolean;
    /** Shown databases of all known ones; undefined until `/databases` is loaded. */
    databaseCount?: { shown: number; total: number };
  }
  | {
    type: "database"; profileId: string; database: string; isDefault: boolean; expanded: boolean; cachedAt?: string;
    /** Redis: `db0` (the index is `database`) and the number of keys from INFO keyspace. */
    displayName?: string; redisKeyCount?: number;
  }
  | { type: "redisFolder"; profileId: string; database: string; prefix: string; name: string; keyCount: number; expanded: boolean }
  | { type: "redisKey"; profileId: string; database: string; name: string; keyInfo: RedisKeyInfo }
  | {
    type: "redisMore"; profileId: string; database: string; loadedCount: number; totalCount?: number;
    status: "idle" | "loading" | "error"; message?: string;
  }
  /** S3: a folder (expands to its entries) or a file (a Parquet file expands to its columns). */
  | { type: "file"; profileId: string; entry: FileEntry; expandable: boolean; expanded: boolean }
  | {
    type: "fileMore"; profileId: string; folder: string; loadedCount: number;
    status: "idle" | "loading" | "error"; message?: string;
  }
  | {
    type: "schema"; profileId: string; database: string; schema: string; expanded: boolean;
    total?: number; comment?: string; cachedAt?: string;
  }
  | { type: "group"; profileId: string; groupId: string; label: string; count: number; expanded: boolean; kind: ObjectKind }
  | {
    type: "object"; profileId: string; database: string; schema: string; object: SchemaObject;
    expandable: boolean; expanded: boolean;
  }
  /** One connection's saved consoles (shown in the bottom Consoles panel, labelled with the connection name). */
  | { type: "consoles"; profileId: string; expanded: boolean; count?: number }
  | { type: "console"; profileId: string; console: ConsoleInfo }
  | { type: "column"; column: DescribedColumn }
  | { type: "subgroup"; subgroupId: string; label: string; count: number; expanded: boolean }
  | { type: "detail"; label: string; value: string }
  | { type: "status"; statusKind: "loading" | "error" | "note"; message: string; reload?: ReloadTarget }
);

export interface FlattenProfile {
  id: string; kind: Kind; name: string;
  /** The default database (Redis: the index as text). */
  database?: string;
  /** Production connection; listed in the Production section. */
  prod?: boolean;
  /** Server host; with no explicit `environment`, a loopback host puts a non-prod connection in Local, any other in Dev. */
  host?: string;
  /** The user's explicit section choice for a non-prod connection. */
  environment?: "dev" | "local";
}

const LOOPBACK_HOST_PATTERN = /^(localhost|127(\.\d{1,3}){3}|\[?::1\]?|0\.0\.0\.0)$/i;

/** Production wins; then the user's explicit choice; otherwise loopback hosts are Local and everything else is Dev. */
export function connectionSectionOf(profile: Pick<FlattenProfile, "prod" | "host" | "environment">): ConnectionSectionId {
  if (profile.prod === true) return "prod";
  if (profile.environment) return profile.environment;
  return LOOPBACK_HOST_PATTERN.test((profile.host ?? "").trim()) ? "local" : "dev";
}

export interface FlattenInput {
  profiles: readonly FlattenProfile[];
  expanded: ReadonlySet<string>;
  data: ExplorerDataReader;
  /** The saved database choice of a connection; omitted = show every database. */
  databaseSelection?: (profileId: string) => DatabaseSelection | undefined;
}

// ---------- per-listing index (cached per SchemaNode, so toggling stays cheap for 20,000 objects) ----------

interface NodeIndex {
  groupItems: Map<string, SchemaObject[]>;
  partitionsByParent: Map<string, SchemaObject[]>;
}

const nodeIndexCache = new WeakMap<SchemaNode, { groups: readonly GroupDefinition[]; index: NodeIndex }>();

function partitionParentKey(schema: string, tableName: string): string {
  return joinKey(schema, tableName);
}

function indexNode(node: SchemaNode, groups: readonly GroupDefinition[]): NodeIndex {
  const cached = nodeIndexCache.get(node);
  if (cached && cached.groups === groups) return cached.index;

  const groupIdByKind = new Map<ObjectKind, string>();
  for (const group of groups) for (const kind of group.kinds) groupIdByKind.set(kind, group.id);

  const tableLikeNames = new Set<string>();
  for (const schemaObject of node.objects) {
    if (schemaObject.kind === "table" || schemaObject.kind === "partitioned_table" || schemaObject.kind === "partition") {
      tableLikeNames.add(schemaObject.name);
    }
  }

  const groupItems = new Map<string, SchemaObject[]>();
  const partitionsByParent = new Map<string, SchemaObject[]>();
  for (const schemaObject of node.objects) {
    const nestsUnderParent = schemaObject.parent !== undefined
      && (schemaObject.parentSchema === undefined || schemaObject.parentSchema === node.name)
      && tableLikeNames.has(schemaObject.parent);
    if (nestsUnderParent) {
      const parentKey = partitionParentKey(node.name, schemaObject.parent as string);
      const siblings = partitionsByParent.get(parentKey);
      if (siblings) siblings.push(schemaObject);
      else partitionsByParent.set(parentKey, [schemaObject]);
      continue;
    }
    const groupId = groupIdByKind.get(schemaObject.kind);
    if (groupId === undefined) continue;
    const items = groupItems.get(groupId);
    if (items) items.push(schemaObject);
    else groupItems.set(groupId, [schemaObject]);
  }
  const index = { groupItems, partitionsByParent };
  nodeIndexCache.set(node, { groups, index });
  return index;
}

// ---------- flattening ----------

interface FlattenContext {
  rows: ExplorerRow[];
  expanded: ReadonlySet<string>;
  data: ExplorerDataReader;
  profile: FlattenProfile;
  databaseSelection?: (profileId: string) => DatabaseSelection | undefined;
}

function statusRow(
  context: FlattenContext, parentKey: string, depth: number, loadable: Loadable<unknown> | undefined, reload: ReloadTarget,
): boolean {
  if (loadable?.status === "loaded") return false;
  if (loadable?.status === "error") {
    context.rows.push({
      key: joinKey("st", parentKey), depth, type: "status", statusKind: "error", message: loadable.message, reload,
    });
  } else {
    context.rows.push({ key: joinKey("st", parentKey), depth, type: "status", statusKind: "loading", message: "Loading…" });
  }
  return true;
}

function groupKindIcon(group: GroupDefinition): ObjectKind {
  return group.kinds[0];
}

function emitDescription(
  context: FlattenContext, identityKey: string, depth: number, reload: ReloadTarget,
): void {
  const description = context.data.description(identityKey);
  if (statusRow(context, identityKey, depth, description, reload)) return;
  if (description?.status !== "loaded") return;
  const described = description.value;
  for (const column of described.columns) {
    context.rows.push({ key: columnKey(identityKey, column.name), depth, type: "column", column });
  }
  const subgroups: { id: string; label: string; details: { label: string; value: string }[] }[] = [];
  const constraintDetail = (constraint: ObjectDescription["constraints"][number]) => ({
    label: constraint.name, value: `${constraint.type.replace("_", " ")}: ${constraint.definition}`,
  });
  subgroups.push({
    id: "keys", label: "Keys",
    details: described.constraints.filter((constraint) => (
      constraint.type === "primary_key" || constraint.type === "foreign_key" || constraint.type === "unique"
    )).map(constraintDetail),
  });
  subgroups.push({
    id: "indexes", label: "Indexes",
    details: described.indexes.map((index) => ({ label: index.name, value: index.definition })),
  });
  subgroups.push({
    id: "constraints", label: "Constraints",
    details: described.constraints.filter((constraint) => (
      constraint.type === "check" || constraint.type === "exclusion"
    )).map(constraintDetail),
  });
  subgroups.push({
    id: "triggers", label: "Triggers",
    details: described.triggers.map((trigger) => ({ label: trigger.name, value: trigger.definition })),
  });
  if (described.engine) {
    const engine = described.engine;
    const engineDetails: { label: string; value: string }[] = [];
    if (engine.partitionKey) engineDetails.push({ label: "partition by", value: engine.partitionKey });
    if (engine.sortingKey) engineDetails.push({ label: "sorting key", value: engine.sortingKey });
    if (engine.primaryKey) engineDetails.push({ label: "primary key", value: engine.primaryKey });
    if (engine.samplingKey) engineDetails.push({ label: "sampling key", value: engine.samplingKey });
    if (engine.ttl) engineDetails.push({ label: "TTL", value: engine.ttl });
    subgroups.push({ id: "engine", label: `Engine · ${engine.engine}`, details: engineDetails });
  }
  for (const subgroup of subgroups) {
    if (subgroup.details.length === 0) continue;
    const key = subgroupKey(identityKey, subgroup.id);
    const isExpanded = context.expanded.has(key);
    context.rows.push({
      key, depth, type: "subgroup", subgroupId: subgroup.id, label: subgroup.label,
      count: subgroup.details.length, expanded: isExpanded,
    });
    if (!isExpanded) continue;
    for (const detail of subgroup.details) {
      context.rows.push({ key: detailKey(key, detail.label), depth: depth + 1, type: "detail", label: detail.label, value: detail.value });
    }
  }
}

function emitObject(
  context: FlattenContext, index: NodeIndex, nodeName: string, database: string, schema: string,
  object: SchemaObject, depth: number,
): void {
  const identityKey = objectKey(context.profile.id, database, schema, object);
  const partitions = index.partitionsByParent.get(partitionParentKey(nodeName, object.name));
  const expandable = isDescribable(object.kind) || partitions !== undefined;
  const isExpanded = expandable && context.expanded.has(identityKey);
  context.rows.push({
    key: identityKey, depth, type: "object", profileId: context.profile.id, database, schema, object,
    expandable, expanded: isExpanded,
  });
  if (!isExpanded) return;
  if (partitions) {
    for (const partition of partitions) emitObject(context, index, nodeName, database, schema, partition, depth + 1);
  }
  if (isDescribable(object.kind)) {
    emitDescription(context, identityKey, depth + 1, {
      type: "description", profileId: context.profile.id, database, schema, object,
    });
  }
}

function emitGroups(
  context: FlattenContext, node: SchemaNode, groups: readonly GroupDefinition[], scopeKey: string,
  database: string, schema: string, depth: number,
): void {
  const index = indexNode(node, groups);
  for (const group of groups) {
    const items = index.groupItems.get(group.id);
    if (!items || items.length === 0) continue;
    const key = groupKey(scopeKey, group.id);
    const isExpanded = context.expanded.has(key);
    context.rows.push({
      key, depth, type: "group", profileId: context.profile.id, groupId: group.id, label: group.label,
      count: items.length, expanded: isExpanded, kind: groupKindIcon(group),
    });
    if (!isExpanded) continue;
    for (const item of items) emitObject(context, index, node.name, database, schema, item, depth + 1);
  }
}

/** The non-global node of an `/objects` response (Postgres: the schema; ClickHouse: the database). */
export function primaryNode(objectsResult: ObjectsResult, nodeName: string): SchemaNode | undefined {
  return objectsResult.schemas.find((node) => !node.global && node.name === nodeName)
    ?? objectsResult.schemas.find((node) => !node.global);
}

export function globalNode(objectsResult: ObjectsResult): SchemaNode | undefined {
  return objectsResult.schemas.find((node) => node.global);
}

function orderedDatabases(databases: readonly DatabaseInfo[]): DatabaseInfo[] {
  return [...databases].sort((left, right) => Number(right.isDefault) - Number(left.isDefault));
}

function totalCount(counts: SchemasResult["schemas"][number]["counts"]): number | undefined {
  if (!counts) return undefined;
  let total = 0;
  for (const kindCount of Object.values(counts)) total += kindCount ?? 0;
  return total;
}

function emitPostgresDatabase(context: FlattenContext, database: DatabaseInfo, depth: number): void {
  const profileId = context.profile.id;
  const schemas = context.data.schemas(profileId, database.name);
  if (statusRow(context, databaseKey(profileId, database.name), depth, schemas, { type: "schemas", profileId, database: database.name })) return;
  if (schemas?.status !== "loaded") return;
  for (const schemaSummary of schemas.value.schemas) {
    const key = schemaKey(profileId, database.name, schemaSummary.name);
    const isExpanded = context.expanded.has(key);
    const objects = context.data.objects(profileId, database.name, schemaSummary.name);
    context.rows.push({
      key, depth, type: "schema", profileId, database: database.name, schema: schemaSummary.name, expanded: isExpanded,
      total: totalCount(schemaSummary.counts), comment: schemaSummary.comment,
      cachedAt: objects?.status === "loaded" ? objects.value.cachedAt : undefined,
    });
    if (!isExpanded) continue;
    const reload: ReloadTarget = { type: "objects", profileId, database: database.name, schema: schemaSummary.name };
    if (statusRow(context, key, depth + 1, objects, reload)) continue;
    if (objects?.status !== "loaded") continue;
    const node = primaryNode(objects.value, schemaSummary.name);
    if (node) emitGroups(context, node, POSTGRES_GROUPS, key, database.name, schemaSummary.name, depth + 1);
    if (objects.value.truncated) {
      const shown = node?.objects.length ?? 0;
      context.rows.push({
        key: joinKey("trunc", key), depth: depth + 1, type: "status", statusKind: "note",
        message: `showing first ${shown.toLocaleString("en-US")}`, reload: { ...reload, type: "allObjects" },
      });
    }
  }
}

function emitClickHouseDatabase(context: FlattenContext, database: DatabaseInfo, depth: number): void {
  const profileId = context.profile.id;
  const key = databaseKey(profileId, database.name);
  const objects = context.data.objects(profileId, database.name, "");
  if (statusRow(context, key, depth, objects, { type: "objects", profileId, database: database.name, schema: "" })) return;
  if (objects?.status !== "loaded") return;
  const node = primaryNode(objects.value, database.name);
  if (node) emitGroups(context, node, CLICKHOUSE_GROUPS, key, database.name, database.name, depth);
  if (objects.value.truncated) {
    context.rows.push({
      key: joinKey("trunc", key), depth, type: "status", statusKind: "note",
      message: `showing first ${(node?.objects.length ?? 0).toLocaleString("en-US")}`,
      reload: { type: "allObjects", profileId, database: database.name, schema: "" },
    });
  }
}

// ---------- Redis ----------

function emitRedisFolder(
  context: FlattenContext, database: string, folder: RedisFolder, depth: number,
): void {
  const profileId = context.profile.id;
  for (const childFolder of folder.folders) {
    const key = redisFolderKey(profileId, database, childFolder.prefix);
    const isExpanded = context.expanded.has(key);
    context.rows.push({
      key, depth, type: "redisFolder", profileId, database, prefix: childFolder.prefix, name: childFolder.name,
      keyCount: childFolder.keyCount, expanded: isExpanded,
    });
    if (isExpanded) emitRedisFolder(context, database, childFolder, depth + 1);
  }
  for (const leaf of folder.leaves) {
    context.rows.push({
      key: redisKeyNodeKey(profileId, database, leaf.keyInfo.key), depth, type: "redisKey", profileId, database,
      name: leaf.name, keyInfo: leaf.keyInfo,
    });
  }
}

function emitRedisKeys(context: FlattenContext, database: string, keyCount: number, depth: number): void {
  const profileId = context.profile.id;
  const listing = context.data.redisKeys?.(profileId, database);
  const databaseRowKey = databaseKey(profileId, database);
  if (statusRow(context, databaseRowKey, depth, listing, { type: "redisKeys", profileId, database })) return;
  if (listing?.status !== "loaded") return;
  const { keys, done, more } = listing.value;
  if (keys.length === 0 && done) {
    context.rows.push({ key: joinKey("none", databaseRowKey), depth, type: "status", statusKind: "note", message: "no keys" });
    return;
  }
  emitRedisFolder(context, database, buildRedisKeyTree(keys), depth);
  if (done) return;
  context.rows.push({
    key: redisMoreKey(profileId, database), depth, type: "redisMore", profileId, database, loadedCount: keys.length,
    totalCount: keyCount > keys.length ? keyCount : undefined,
    status: more?.status ?? "idle", message: more?.status === "error" ? more.message : undefined,
  });
}

function emitRedisConnection(context: FlattenContext, connectionRowKey: string): void {
  const { profile } = context;
  const databases = context.data.redisDatabases?.(profile.id);
  if (statusRow(context, connectionRowKey, 1, databases, { type: "redisDatabases", profileId: profile.id })) return;
  if (databases?.status !== "loaded") return;
  const defaultIndex = defaultRedisDatabaseIndex(profile.database);
  for (const entry of redisDatabaseEntries(databases.value.databases, defaultIndex)) {
    const database = String(entry.index);
    const rowKey = databaseKey(profile.id, database);
    const isExpanded = context.expanded.has(rowKey);
    context.rows.push({
      key: rowKey, depth: 1, type: "database", profileId: profile.id, database, isDefault: entry.index === defaultIndex,
      expanded: isExpanded, displayName: `db${entry.index}`, redisKeyCount: entry.keys,
    });
    if (isExpanded) emitRedisKeys(context, database, entry.keys, 2);
  }
}

// ---------- S3 ----------

function emitFolder(context: FlattenContext, parentKey: string, folder: string, depth: number): void {
  const profileId = context.profile.id;
  const listing = context.data.files?.(profileId, folder);
  if (statusRow(context, parentKey, depth, listing, { type: "files", profileId, folder })) return;
  if (listing?.status !== "loaded") return;
  const { entries, nextToken, more } = listing.value;
  if (entries.length === 0 && !nextToken) {
    context.rows.push({ key: joinKey("none", parentKey), depth, type: "status", statusKind: "note", message: "empty folder" });
    return;
  }
  for (const entry of entries) {
    const key = fileKey(profileId, entry.path);
    const expandable = entry.folder || isParquetFile(entry.name);
    const isExpanded = expandable && context.expanded.has(key);
    context.rows.push({ key, depth, type: "file", profileId, entry, expandable, expanded: isExpanded });
    if (!isExpanded) continue;
    if (entry.folder) {
      emitFolder(context, key, entry.path, depth + 1);
      continue;
    }
    const description = context.data.fileDescription?.(profileId, entry.path);
    if (statusRow(context, key, depth + 1, description, { type: "fileDescription", profileId, path: entry.path })) continue;
    if (description?.status !== "loaded") continue;
    for (const column of description.value.columns) {
      context.rows.push({ key: columnKey(key, column.name), depth: depth + 1, type: "column", column });
    }
  }
  if (nextToken) {
    context.rows.push({
      key: fileMoreKey(profileId, folder), depth, type: "fileMore", profileId, folder, loadedCount: entries.length,
      status: more?.status ?? "idle", message: more?.status === "error" ? more.message : undefined,
    });
  }
}

function emitConnection(context: FlattenContext): void {
  const { profile } = context;
  const key = connectionKey(profile.id);
  const expandable = profile.kind === "postgres" || profile.kind === "clickhouse" || profile.kind === "redis" || profile.kind === "s3";
  const isExpanded = expandable && context.expanded.has(key);
  const connectionRow: Extract<ExplorerRow, { type: "connection" }> = {
    key, depth: 0, type: "connection", profileId: profile.id, expandable, expanded: isExpanded,
  };
  context.rows.push(connectionRow);
  if (profile.kind === "redis") {
    if (isExpanded) emitRedisConnection(context, key);
    return;
  }
  if (profile.kind === "s3") {
    if (isExpanded) emitFolder(context, key, "", 1);
    return;
  }
  const databases = context.data.databases(profile.id);
  const shownDatabases = databases?.status === "loaded"
    ? (context.databaseSelection
      ? visibleDatabases(databases.value.databases, context.databaseSelection(profile.id))
      : databases.value.databases)
    : [];
  if (databases?.status === "loaded") {
    connectionRow.databaseCount = { shown: shownDatabases.length, total: databases.value.databases.length };
  }
  if (!isExpanded) return;

  if (statusRow(context, key, 1, databases, { type: "databases", profileId: profile.id })) return;
  if (databases?.status !== "loaded") return;

  let globalFunctions: SchemaNode | undefined;
  for (const database of orderedDatabases(shownDatabases)) {
    const databaseRowKey = databaseKey(profile.id, database.name);
    const isDatabaseExpanded = context.expanded.has(databaseRowKey);
    const databaseObjects = profile.kind === "clickhouse"
      ? context.data.objects(profile.id, database.name, "") : undefined;
    context.rows.push({
      key: databaseRowKey, depth: 1, type: "database", profileId: profile.id, database: database.name,
      isDefault: database.isDefault, expanded: isDatabaseExpanded,
      cachedAt: databaseObjects?.status === "loaded" ? databaseObjects.value.cachedAt
        : profile.kind === "postgres" ? databases.value.cachedAt : undefined,
    });
    if (databaseObjects?.status === "loaded" && !globalFunctions) globalFunctions = globalNode(databaseObjects.value);
    if (!isDatabaseExpanded) continue;
    if (profile.kind === "postgres") emitPostgresDatabase(context, database, 2);
    else emitClickHouseDatabase(context, database, 2);
  }

  if (profile.kind === "clickhouse" && globalFunctions && globalFunctions.objects.length > 0) {
    const functionsKey = groupKey(key, GLOBAL_FUNCTIONS_GROUP_ID);
    const isFunctionsExpanded = context.expanded.has(functionsKey);
    context.rows.push({
      key: functionsKey, depth: 1, type: "group", profileId: profile.id, groupId: GLOBAL_FUNCTIONS_GROUP_ID,
      label: "Functions", count: globalFunctions.objects.length, expanded: isFunctionsExpanded, kind: "function",
    });
    if (isFunctionsExpanded) {
      for (const userFunction of globalFunctions.objects) {
        const functionKey = objectKey(profile.id, "", "", userFunction);
        context.rows.push({
          key: functionKey, depth: 2, type: "object", profileId: profile.id, database: "", schema: "",
          object: userFunction, expandable: false, expanded: false,
        });
      }
    }
  }
}

/** One connection's group in the Consoles panel (depth 0), with its saved consoles (depth 1) when expanded. */
function emitConsoles(context: FlattenContext): void {
  if (!context.data.consoles) return;
  const profileId = context.profile.id;
  const key = consolesKey(profileId);
  const isExpanded = context.expanded.has(key);
  const consoles = context.data.consoles(profileId);
  context.rows.push({
    key, depth: 0, type: "consoles", profileId, expanded: isExpanded,
    count: consoles?.status === "loaded" ? consoles.value.length : undefined,
  });
  if (!isExpanded) return;
  if (statusRow(context, key, 1, consoles, { type: "consoles", profileId })) return;
  if (consoles?.status !== "loaded") return;
  for (const savedConsole of consoles.value) {
    context.rows.push({ key: consoleKey(profileId, savedConsole.id), depth: 1, type: "console", profileId, console: savedConsole });
  }
}

/** The connections in sidebar order: Prod, then Dev, then Local (each keeps its own order). */
function profilesInSectionOrder(profiles: readonly FlattenProfile[]): FlattenProfile[] {
  return (["prod", "dev", "local"] as const).flatMap((sectionId) => profiles.filter((profile) => connectionSectionOf(profile) === sectionId));
}

/** Flattens the expanded part of the tree (all connections) into the rows the virtualized list renders. */
export function flattenExplorer(input: FlattenInput): ExplorerRow[] {
  const rows: ExplorerRow[] = [];
  const sections: { sectionId: ConnectionSectionId; label: string; sectionProfiles: FlattenProfile[] }[] = [
    { sectionId: "prod", label: "Prod", sectionProfiles: [] },
    { sectionId: "dev", label: "Dev", sectionProfiles: [] },
    { sectionId: "local", label: "Local", sectionProfiles: [] },
  ];
  for (const profile of input.profiles) {
    sections.find((section) => section.sectionId === connectionSectionOf(profile))?.sectionProfiles.push(profile);
  }
  // Headers only help when more than one group exists; a list of one kind stays flat.
  const showSections = sections.filter((section) => section.sectionProfiles.length > 0).length > 1;
  for (const { sectionId, label, sectionProfiles } of sections) {
    if (sectionProfiles.length === 0) continue;
    if (showSections) {
      rows.push({ key: joinKey("section", sectionId), depth: 0, type: "section", sectionId, label, count: sectionProfiles.length });
    }
    for (const profile of sectionProfiles) {
      emitConnection({
        rows, expanded: input.expanded, data: input.data, profile, databaseSelection: input.databaseSelection,
      });
    }
  }
  return rows;
}

/** The kind group an object of `kind` is listed under (used to reveal a search hit in the tree). */
export function groupIdForKind(profileKind: Kind, kind: ObjectKind): string | undefined {
  const groups = profileKind === "clickhouse" ? CLICKHOUSE_GROUPS : POSTGRES_GROUPS;
  return groups.find((group) => group.kinds.includes(kind))?.id;
}

/**
 * The rows of the Consoles panel: one group per connection that has saved consoles (a connection whose list is not
 * loaded yet, or is empty, is not shown), prod first. A list that failed to load is shown so its error can be retried.
 */
export function flattenConsoles(input: FlattenInput): ExplorerRow[] {
  const rows: ExplorerRow[] = [];
  if (!input.data.consoles) return rows;
  for (const profile of profilesInSectionOrder(input.profiles)) {
    const consoles = input.data.consoles(profile.id);
    const hasConsoles = consoles?.status === "loaded" && consoles.value.length > 0;
    if (!hasConsoles && consoles?.status !== "error") continue;
    emitConsoles({ rows, expanded: input.expanded, data: input.data, profile, databaseSelection: input.databaseSelection });
  }
  return rows;
}
