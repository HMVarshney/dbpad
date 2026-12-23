import { buildColumnTerm, type ColumnCondition, type SqlDialect } from "../components/columnFilters";
import { appendWhereTerm } from "../components/whereTerms";
import type { ObjectKind, RedisKeySpec } from "../types";

/**
 * A console is an editor plus results; a table tab is one table's rows with WHERE / ORDER BY bars (no editor);
 * a Redis key tab (`redisKey`) is one key's value (header strip + grid or value panel).
 */
export type TabKind = "console" | "table" | "redisKey";

/** What a table tab shows. `schema` is the Postgres schema or the ClickHouse database. */
export interface TableSpec {
  objectKind: ObjectKind;
  schema: string;
  name: string;
  where: string;
  orderBy: string;
}

/** A per-column filter chip of an older version (conditions were bound parameters, not WHERE text). */
export interface LegacyColumnFilter {
  columnIndex: number;
  columnName: string;
  columnType: string;
  condition: ColumnCondition;
}

/** A table spec as saved: tabs of older versions still carry `columnFilters`, which `migratePersistedTabs` folds into `where`. */
export type PersistedTableSpec = TableSpec & { columnFilters?: LegacyColumnFilter[] };

/**
 * The WHERE text that says what the chips said: each chip's condition as a term (new literal rendering), ANDed after
 * the existing text. A chip that selects nothing (an empty value list) adds nothing.
 */
export function whereTextWithColumnFilters(
  whereText: string, columnFilters: readonly LegacyColumnFilter[], dialect: SqlDialect,
): string {
  let migratedText = whereText;
  for (const columnFilter of columnFilters) {
    const term = buildColumnTerm(columnFilter.columnName, columnFilter.columnType, columnFilter.condition, dialect);
    if (term !== "") migratedText = appendWhereTerm(migratedText, term, dialect);
  }
  return migratedText;
}

/** The persisted form of one tab; tabs saved before table tabs existed have no `kind`. */
export interface PersistedTab {
  id: string;
  profileId: string;
  database: string;
  title: string;
  kind?: TabKind;
  table?: PersistedTableSpec;
  redisKey?: RedisKeySpec;
  /** Saved consoles: the server-side console file this tab edits. Absent for DDL tabs and not-yet-migrated tabs. */
  consoleId?: string;
  /** Pinned tabs sit first, skip "Close others"/"Close all" and have no close button. */
  pinned?: boolean;
}

const CONSOLE_TITLE_PATTERN = /^console (\d+)$/;
const DDL_TITLE_SUFFIX = " DDL";

/** `console N`, N one more than the highest console number already used by the connection's tabs. */
export function nextConsoleTitle(existingTitles: readonly string[]): string {
  let highestNumber = 0;
  for (const title of existingTitles) {
    const match = CONSOLE_TITLE_PATTERN.exec(title);
    if (match) highestNumber = Math.max(highestNumber, Number(match[1]));
  }
  return `console ${highestNumber + 1}`;
}

/** The spec without `columnFilters`: they are written into `where` once, and the field is dropped. */
export function migratedTableSpec(persistedSpec: PersistedTableSpec, dialect: SqlDialect): TableSpec {
  const { columnFilters, ...spec } = persistedSpec;
  if (columnFilters === undefined) return spec;
  return { ...spec, where: whereTextWithColumnFilters(spec.where ?? "", columnFilters, dialect) };
}

/**
 * Old tabs (no `kind`) become consoles. Their title was the connection name, so it becomes `console N`
 * per connection, in tab order; DDL tabs keep their `<table> DDL` title.
 */
export function migratePersistedTabs(
  persistedTabs: readonly PersistedTab[], dialectOfProfile: (profileId: string) => SqlDialect | undefined = () => "postgres",
): PersistedTab[] {
  const titlesByProfile = new Map<string, string[]>();
  const migratedTabs: PersistedTab[] = [];
  for (const persistedTab of persistedTabs) {
    if ((persistedTab.kind === "table" && persistedTab.table) || (persistedTab.kind === "redisKey" && persistedTab.redisKey)) {
      const dialect = dialectOfProfile(persistedTab.profileId);
      // dialect unknown (connections not loaded yet): keep the chips, the store migrates them once the profile is known
      migratedTabs.push(persistedTab.table && dialect ? { ...persistedTab, table: migratedTableSpec(persistedTab.table, dialect) } : { ...persistedTab });
      continue;
    }
    const usedTitles = titlesByProfile.get(persistedTab.profileId) ?? [];
    for (const earlierTab of persistedTabs) {
      if (earlierTab.profileId === persistedTab.profileId && earlierTab.kind === "console") usedTitles.push(earlierTab.title);
    }
    const keepsTitle = persistedTab.kind === "console" || persistedTab.title.endsWith(DDL_TITLE_SUFFIX);
    const title = keepsTitle ? persistedTab.title : nextConsoleTitle(usedTitles);
    if (!keepsTitle) usedTitles.push(title);
    titlesByProfile.set(persistedTab.profileId, usedTitles);
    migratedTabs.push({
      id: persistedTab.id, profileId: persistedTab.profileId, database: persistedTab.database, title, kind: "console",
      ...(persistedTab.consoleId === undefined ? {} : { consoleId: persistedTab.consoleId }),
      ...(persistedTab.pinned ? { pinned: true } : {}),
    });
  }
  return migratedTabs;
}

export interface TableTabIdentity {
  id: string;
  profileId: string;
  database: string;
  table: Pick<TableSpec, "schema" | "name">;
}

/**
 * Titles of the open table tabs: the table name; when two tabs share it, the schema is appended (plus the
 * database, then the connection, if the schema alone does not tell them apart); tabs that differ in nothing but
 * their filters (foreign-key navigation) get a counter: `orders`, `orders (2)`.
 */
export function tableTabLabels(
  tableTabs: readonly TableTabIdentity[], profileNameOf: (profileId: string) => string,
): Map<string, string> {
  const detailParts: ((tab: TableTabIdentity) => string)[] = [
    (tab) => tab.table.schema,
    (tab) => tab.database,
    (tab) => profileNameOf(tab.profileId),
  ];
  const labelWithDetail = (tab: TableTabIdentity, detailCount: number): string => {
    if (detailCount === 0) return tab.table.name;
    return `${tab.table.name} (${detailParts.slice(0, detailCount).map((describe) => describe(tab)).join(" · ")})`;
  };
  const tabsByName = new Map<string, TableTabIdentity[]>();
  for (const tab of tableTabs) tabsByName.set(tab.table.name, [...(tabsByName.get(tab.table.name) ?? []), tab]);

  const labels = new Map<string, string>();
  for (const sameNameTabs of tabsByName.values()) {
    // the fewest details that tell at least two of the tabs apart (none: they differ only in their filters)
    let detailCount = 0;
    if (sameNameTabs.length > 1) {
      detailCount = [1, 2, 3].find((candidate) => new Set(sameNameTabs.map((tab) => labelWithDetail(tab, candidate))).size > 1) ?? 0;
    }
    const timesSeen = new Map<string, number>();
    for (const tab of sameNameTabs) {
      const label = labelWithDetail(tab, detailCount);
      const occurrence = (timesSeen.get(label) ?? 0) + 1;
      timesSeen.set(label, occurrence);
      labels.set(tab.id, occurrence === 1 ? label : `${label} (${occurrence})`);
    }
  }
  return labels;
}

/** Hover text of a table tab: `connection · database · schema.table`. */
export function tableTabTooltip(profileName: string, database: string, table: Pick<TableSpec, "schema" | "name">): string {
  const qualified = table.schema ? `${table.schema}.${table.name}` : table.name;
  return [profileName, database, qualified].filter((part) => part !== "").join(" · ");
}

/** How many unpinned result tabs a console keeps; older ones are dropped when a new run adds one. */
export const MAX_KEPT_RESULT_TABS = 10;

/** How many cells those results may hold together (100,000 rows x 20 columns, very roughly 70 MB). */
export const MAX_KEPT_RESULT_CELLS = 2_000_000;

export interface ResultTabSummary {
  id: string;
  pinned: boolean;
  running: boolean;
  /** Unsaved row edits; such a tab is never dropped silently. */
  pendingChanges: number;
  /** Loaded rows x columns. */
  cells: number;
}

/**
 * The oldest unpinned, finished result tabs to drop so that at most `limit` unpinned ones remain, holding at most
 * `cellLimit` cells together. Never `keepId`; the latest result before it is not dropped for its size alone, so
 * running a small statement after a big one does not take the big result away.
 */
export function resultTabsToDrop(
  results: readonly ResultTabSummary[], keepId: string, limit: number = MAX_KEPT_RESULT_TABS, cellLimit: number = MAX_KEPT_RESULT_CELLS,
): string[] {
  const unpinned = results.filter((result) => !result.pinned);
  const latestOtherId = results.filter((result) => result.id !== keepId).at(-1)?.id;
  let excess = unpinned.length - limit;
  let excessCells = unpinned.reduce((total, result) => total + result.cells, 0) - cellLimit;
  const dropped: string[] = [];
  for (const result of results) {
    if (excess <= 0 && excessCells <= 0) break;
    if (result.pinned || result.running || result.pendingChanges > 0 || result.id === keepId) continue;
    if (excess <= 0 && (result.cells === 0 || result.id === latestOtherId)) continue;
    dropped.push(result.id);
    excess -= 1;
    excessCells -= result.cells;
  }
  return dropped;
}

/**
 * What makes two runs "the same statement": identical text apart from surrounding whitespace and trailing semicolons.
 * Whitespace inside the statement is never touched (it may sit in a string literal).
 */
export function statementKey(statementText: string): string {
  return statementText.trim().replace(/[;\s]+$/, "");
}
