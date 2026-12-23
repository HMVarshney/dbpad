/** Table and column names for the SQL editor, from the explorer's cached listings. */
import type { Completion, CompletionContext, CompletionResult } from "@codemirror/autocomplete";
import { syntaxTree } from "@codemirror/language";
import { tablesInStatement, type TableReference } from "../components/statementTables";
import { columnOptions, completionTarget, schemaOptions, tableOptions, type CompletionTarget } from "../components/tableCompletion";
import { cachedColumns, cachedSchemaNames, ensureDatabases, knownDatabaseInfos, objectsForCompletion } from "./explorer";
import type { SqlDialect } from "../components/columnFilters";
import { isDescribable } from "../components/explorer/quoting";
import type { DescribedColumn } from "../types";
import { findProfile, type EditorTab } from "./store";

/** Schemas beyond `public` whose tables are offered without typing the schema first. */
const MAX_LISTED_SCHEMAS = 10;

export function tableCompletionSource(editorTab: EditorTab) {
  return async (context: CompletionContext): Promise<CompletionResult | null> => {
    if (/String|Comment|QuotedIdentifier/.test(syntaxTree(context.state).resolveInner(context.pos, -1).name)) return null;
    const target = completionTarget(context.state.sliceDoc(Math.max(0, context.pos - 2000), context.pos));
    if (!target || (target.prefix === "" && target.qualifier === "" && !context.explicit)) return null;
    const profile = findProfile(editorTab.profileId);
    if (!profile || profile.kind === "redis") return null;

    const database = editorTab.database || profile.database;
    const isStale = () => context.aborted;
    const columns = target.expectsTable ? [] : await columnsAt(context, profile.id, profile.kind, database, target.qualifier, isStale);
    if (target.qualifier && columns.length > 0) return { from: context.pos - target.prefix.length, options: columns, validFor: /^[\w$]*$/ };

    const { options: names, complete } = await (profile.kind === "clickhouse" ? clickHouseOptions : postgresOptions)(
      profile.id, database, target, target.expectsTable ? 50 : -10, isStale,
    );
    const options = [...columns, ...names];
    if (context.aborted || options.length === 0) return null;
    // an incomplete list is asked for again on the next letter
    return { from: context.pos - target.prefix.length, options, validFor: complete ? /^[\w$]*$/ : undefined };
  };
}

/** Columns of the statement's tables; with a qualifier only those of the table it names. */
async function columnsAt(
  context: CompletionContext, profileId: string, dialect: SqlDialect, database: string, qualifier: string, isStale: () => boolean,
): Promise<Completion[]> {
  const { tables, namesAlias } = tablesInStatement(context.state.doc.toString(), context.pos, dialect);
  if (namesAlias) return [];
  const asWritten = (name: string) => (dialect === "postgres" ? name.toLowerCase() : name);
  const wanted = qualifier ? tables.filter((table) => asWritten(table.alias || table.name) === asWritten(qualifier)) : tables;
  const listed = await Promise.all(wanted.map(async (table) => ({
    calledAs: table.alias || table.name, columns: await columnsOfTable(profileId, dialect, database, table, isStale),
  })));
  if (qualifier) return listed.flatMap(({ columns }) => columnOptions(columns, dialect, 40));
  const owners = new Map<string, number>();
  for (const { columns } of listed) for (const column of columns) owners.set(column.name, (owners.get(column.name) ?? 0) + 1);
  return listed.flatMap(({ calledAs, columns }) => (
    columnOptions(columns, dialect, 40, (column) => ((owners.get(column) ?? 0) > 1 ? calledAs : undefined))
  ));
}

async function columnsOfTable(
  profileId: string, dialect: SqlDialect, database: string, table: TableReference, isStale: () => boolean,
): Promise<DescribedColumn[]> {
  const isClickHouse = dialect === "clickhouse";
  const schemas = table.schema ? [table.schema] : isClickHouse ? [database] : listedSchemas(await cachedSchemaNames(profileId, database));
  for (const schema of schemas) {
    const home = isClickHouse ? schema : database;
    const { objects } = await objectsForCompletion(profileId, home, isClickHouse ? "" : schema, table.name, isStale);
    const object = objects.find((candidate) => candidate.name === table.name && isDescribable(candidate.kind));
    if (object) return cachedColumns(profileId, home, schema, object);
  }
  return [];
}

/** `public` first, then a limited number of the others. */
function listedSchemas(names: readonly string[]): string[] {
  return [...names.filter((name) => name === "public"), ...names.filter((name) => name !== "public").slice(0, MAX_LISTED_SCHEMAS)];
}

interface Offer { options: Completion[]; complete: boolean }
const NOTHING: Offer = { options: [], complete: true };

async function clickHouseOptions(
  profileId: string, database: string, { qualifier, prefix }: CompletionTarget, boost: number, isStale: () => boolean,
): Promise<Offer> {
  await ensureDatabases(profileId);
  const databaseNames = knownDatabaseInfos(profileId).map((info) => info.name);
  // an unknown qualifier is a table alias
  if (qualifier && !databaseNames.includes(qualifier)) return NOTHING;
  const listed = qualifier || database;
  const { objects, complete } = listed ? await objectsForCompletion(profileId, listed, "", prefix, isStale) : { objects: [], complete: true };
  const tables = tableOptions(objects, "clickhouse", boost);
  return { options: qualifier ? tables : [...tables, ...schemaOptions(databaseNames, "clickhouse", boost - 20)], complete };
}

async function postgresOptions(
  profileId: string, database: string, { qualifier, prefix }: CompletionTarget, boost: number, isStale: () => boolean,
): Promise<Offer> {
  const schemaNames = await cachedSchemaNames(profileId, database);
  if (qualifier && !schemaNames.includes(qualifier)) return NOTHING;
  const listed = qualifier ? [qualifier] : listedSchemas(schemaNames);
  const listings = await Promise.all(listed.map(async (schema) => {
    const { objects, complete } = await objectsForCompletion(profileId, database, schema, prefix, isStale);
    const isBare = qualifier !== "" || schema === "public";
    return { options: tableOptions(objects, "postgres", isBare ? boost : boost - 10, isBare ? undefined : schema), complete };
  }));
  return {
    options: [...listings.flatMap((listing) => listing.options), ...(qualifier ? [] : schemaOptions(schemaNames, "postgres", boost - 20))],
    complete: listings.every((listing) => listing.complete),
  };
}
