/** Table names for the SQL editor, from the explorer's cached listings. */
import type { Completion, CompletionContext, CompletionResult } from "@codemirror/autocomplete";
import { syntaxTree } from "@codemirror/language";
import { completionTarget, schemaOptions, tableOptions } from "../components/tableCompletion";
import { cachedObjects, cachedSchemaNames, ensureDatabases, knownDatabaseInfos } from "./explorer";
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

    const options = await (profile.kind === "clickhouse" ? clickHouseOptions : postgresOptions)(
      profile.id, editorTab.database || profile.database, target.qualifier, target.expectsTable ? 50 : -10,
    );
    if (context.aborted || options.length === 0) return null;
    return { from: context.pos - target.prefix.length, options, validFor: /^[\w$]*$/ };
  };
}

async function clickHouseOptions(profileId: string, database: string, qualifier: string, boost: number): Promise<Completion[]> {
  await ensureDatabases(profileId);
  const databaseNames = knownDatabaseInfos(profileId).map((info) => info.name);
  // an unknown qualifier is a table alias
  if (qualifier) return databaseNames.includes(qualifier) ? tableOptions(await cachedObjects(profileId, qualifier, ""), "clickhouse", boost) : [];
  return [
    ...(database ? tableOptions(await cachedObjects(profileId, database, ""), "clickhouse", boost) : []),
    ...schemaOptions(databaseNames, "clickhouse", boost - 20),
  ];
}

async function postgresOptions(profileId: string, database: string, qualifier: string, boost: number): Promise<Completion[]> {
  const schemaNames = await cachedSchemaNames(profileId, database);
  if (qualifier) return schemaNames.includes(qualifier) ? tableOptions(await cachedObjects(profileId, database, qualifier), "postgres", boost) : [];
  const otherSchemas = schemaNames.filter((name) => name !== "public");
  const listed = [...(schemaNames.includes("public") ? ["public"] : []), ...otherSchemas.slice(0, MAX_LISTED_SCHEMAS)];
  const tables = await Promise.all(listed.map(async (schema) => (
    tableOptions(await cachedObjects(profileId, database, schema), "postgres", schema === "public" ? boost : boost - 10, schema === "public" ? undefined : schema)
  )));
  return [...tables.flat(), ...schemaOptions(schemaNames, "postgres", boost - 20)];
}
