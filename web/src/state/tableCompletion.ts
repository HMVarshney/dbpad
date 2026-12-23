/** Table names for the SQL editor, from the explorer's cached listings. */
import type { Completion, CompletionContext, CompletionResult } from "@codemirror/autocomplete";
import { syntaxTree } from "@codemirror/language";
import { completionTarget, schemaOptions, tableOptions, type CompletionTarget } from "../components/tableCompletion";
import { cachedSchemaNames, ensureDatabases, knownDatabaseInfos, objectsForCompletion } from "./explorer";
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

    const { options, complete } = await (profile.kind === "clickhouse" ? clickHouseOptions : postgresOptions)(
      profile.id, editorTab.database || profile.database, target, target.expectsTable ? 50 : -10, () => context.aborted,
    );
    if (context.aborted || options.length === 0) return null;
    // an incomplete list is asked for again on the next letter
    return { from: context.pos - target.prefix.length, options, validFor: complete ? /^[\w$]*$/ : undefined };
  };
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
  const otherSchemas = schemaNames.filter((name) => name !== "public");
  const listed = qualifier ? [qualifier] : [...(schemaNames.includes("public") ? ["public"] : []), ...otherSchemas.slice(0, MAX_LISTED_SCHEMAS)];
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
