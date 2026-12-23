import type { SqlDialect } from "./columnFilters";
import { lexSql, type SqlToken } from "./format/sqlTokens";
import { RESERVED_WORDS } from "./tableCompletion";

export interface TableReference { schema: string; name: string; alias: string }

const TABLE_INTRODUCERS: ReadonlySet<string> = new Set(["from", "join", "update", "into"]);
const NOT_AN_ALIAS: ReadonlySet<string> = new Set([
  ...RESERVED_WORDS, "set", "values", "final", "sample", "prewhere", "settings", "format", "global", "any", "asof", "semi", "anti", "array",
]);

/** The tables named in the statement around `cursor`; `namesAlias` = the word at the cursor is a table's new alias. */
export function tablesInStatement(text: string, cursor: number, dialect: SqlDialect): { tables: TableReference[]; namesAlias: boolean } {
  const all = lexSql(text, dialect === "postgres" ? "postgresql" : "clickhouse").tokens
    .filter((token) => token.kind !== "lineComment" && token.kind !== "blockComment");
  const isSemicolon = (token: SqlToken) => token.value === ";";
  const start = all.filter(isSemicolon).filter((token) => token.end <= cursor).map((token) => all.indexOf(token)).pop() ?? -1;
  const end = all.findIndex((token, index) => index > start && isSemicolon(token));
  const tokens = all.slice(start + 1, end < 0 ? undefined : end);

  const isName = (token: SqlToken | undefined): token is SqlToken => (
    token?.kind === "quotedIdentifier" || (token?.kind === "word" && !NOT_AN_ALIAS.has(token.value))
  );
  const nameOf = (token: SqlToken): string => {
    const raw = text.slice(token.start, token.end);
    if (token.kind === "word") return dialect === "postgres" ? raw.toLowerCase() : raw;
    return raw.slice(1, -1).replaceAll(raw[0] + raw[0], raw[0]).replace(/\\(.)/g, dialect === "clickhouse" ? "$1" : "$&");
  };
  const tables: TableReference[] = [];
  let namesAlias = false;

  tokens.forEach((introducer, introducerIndex) => {
    if (introducer.kind !== "word" || !TABLE_INTRODUCERS.has(introducer.value)) return;
    let index = introducerIndex + 1;
    for (;;) {
      let nameToken = tokens[index];
      if (!isName(nameToken)) return;
      let schema = "";
      if (tokens[index + 1]?.value === "." && isName(tokens[index + 2])) {
        schema = nameOf(nameToken);
        index += 2;
        nameToken = tokens[index];
      }
      index += 1;
      // `numbers(10)` is a table function; `INSERT INTO t (a, b)` is not
      if (tokens[index]?.value === "(" && introducer.value !== "into") return;
      if (tokens[index]?.value === "as") index += 1;
      const aliasToken = isName(tokens[index]) ? tokens[index] : undefined;
      if (aliasToken) {
        index += 1;
        if (aliasToken.end === cursor) namesAlias = true;
      }
      if (nameToken.end !== cursor) tables.push({ schema, name: nameOf(nameToken), alias: aliasToken ? nameOf(aliasToken) : "" });
      if (tokens[index]?.value !== "," || introducer.value !== "from") return;
      index += 1;
    }
  });
  return { tables, namesAlias };
}
