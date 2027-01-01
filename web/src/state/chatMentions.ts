/** `#table` mentions in a chat question: finding them in the text and naming the tables they stand for. Pure. */
import type { Kind, SearchHit } from "../types";

export interface MentionedTable {
  profileId: string;
  database: string;
  /** Postgres only; "" otherwise. */
  schema: string;
  name: string;
}

export interface ChatMention {
  /** As written in the question, with the #. */
  text: string;
  /** One when picked from the list; every match when the user typed part of a name. */
  tables: MentionedTable[];
  /** There are more matches than listed. */
  more: boolean;
}

/** The most tables sent to the model for one partial name. */
export const MAX_MENTION_MATCHES = 10;

const NAME_CHARACTERS = "[\\p{L}\\p{N}_$.-]";
const MENTION_PATTERN = new RegExp(`(?<![\\p{L}\\p{N}_#&/])#(${NAME_CHARACTERS}+)`, "gu");
const OPEN_MENTION_PATTERN = new RegExp(`(?:^|[^\\p{L}\\p{N}_#&/])#(${NAME_CHARACTERS}*)$`, "u");

/** The mention being typed at the caret; `start` is the position of its #. */
export function mentionAtCaret(draft: string, caret: number): { start: number; query: string } | undefined {
  const match = OPEN_MENTION_PATTERN.exec(draft.slice(0, caret));
  return match ? { start: caret - match[1].length - 1, query: match[1] } : undefined;
}

export function mentionText(kind: Kind, hit: SearchHit): string {
  const container = kind === "postgres" ? hit.schema : hit.database || hit.schema;
  return `#${container ? `${container}.` : ""}${hit.name}`;
}

export function mentionedTable(profileId: string, kind: Kind, searchedDatabase: string, hit: SearchHit): MentionedTable {
  return kind === "postgres"
    ? { profileId, database: hit.database || searchedDatabase, schema: hit.schema, name: hit.name }
    : { profileId, database: hit.database || hit.schema, schema: "", name: hit.name };
}

/** Positions of `text` in the draft where it is not just the beginning of a longer name. */
function positionsOf(draft: string, text: string): number[] {
  const positions: number[] = [];
  for (let position = draft.indexOf(text); position >= 0; position = draft.indexOf(text, position + 1)) {
    const rest = draft.slice(position + text.length);
    if (!new RegExp(`^(?:[.-]*[\\p{L}\\p{N}_$])`, "u").test(rest)) positions.push(position);
  }
  return positions;
}

/** The picked tables whose text is still in the question. */
export function keptMentions(draft: string, picked: readonly ChatMention[]): ChatMention[] {
  return picked.filter((mention) => positionsOf(draft, mention.text).length > 0);
}

/** Adds a picked table. The same text may stand for tables on two connections while the draft still holds the first. */
export function withPicked(draft: string, picked: readonly ChatMention[], text: string, table: MentionedTable): ChatMention[] {
  const kept = keptMentions(draft, picked);
  const existing = kept.find((mention) => mention.text === text);
  const isSame = (candidate: MentionedTable) => JSON.stringify(candidate) === JSON.stringify(table);
  const tables = existing ? [...existing.tables.filter((candidate) => !isSame(candidate)), table] : [table];
  return [...kept.filter((mention) => mention.text !== text), { text, tables, more: false }];
}

/** What the user typed after a # without picking a table, without the #. A number alone ("issue #42") is not a name. */
export function partialNames(draft: string, picked: readonly ChatMention[]): string[] {
  let remaining = draft;
  // longest first: "#shop.orders_old" must not leave "_old" behind after "#shop.orders"
  for (const mention of [...picked].sort((left, right) => right.text.length - left.text.length)) {
    for (const position of positionsOf(remaining, mention.text).reverse()) {
      remaining = `${remaining.slice(0, position)}${" ".repeat(mention.text.length)}${remaining.slice(position + mention.text.length)}`;
    }
  }
  const names = [...remaining.matchAll(MENTION_PATTERN)]
    .map((match) => match[1].replace(/[.-]+$/, ""))
    .filter((name) => name.length >= 2 && /\p{L}/u.test(name));
  return [...new Set(names)];
}

/**
 * Exact names first, then names starting with the text, then the rest, shorter names before longer ones; so no connection
 * or database pushes better matches of another one down.
 */
export function rankByName<Item>(items: readonly Item[], query: string, nameOf: (item: Item) => string): Item[] {
  const wanted = query.slice(query.indexOf(".") + 1).toLowerCase();
  const rankOf = (item: Item) => {
    const name = nameOf(item).toLowerCase();
    return name === wanted ? 0 : name.startsWith(wanted) ? 1 : 2;
  };
  return [...items].sort((left, right) => rankOf(left) - rankOf(right) || nameOf(left).length - nameOf(right).length);
}

/** The tables a partial name stands for: only those with exactly that name when there are any. */
export function mentionOfMatches(partialName: string, tables: readonly MentionedTable[], truncated: boolean): ChatMention {
  const wanted = partialName.toLowerCase();
  const exact = tables.filter((table) => [table.name, `${table.schema || table.database}.${table.name}`]
    .some((name) => name.toLowerCase() === wanted));
  const matches = exact.length > 0 ? exact : tables;
  return {
    text: `#${partialName}`, tables: matches.slice(0, MAX_MENTION_MATCHES),
    more: matches.length > MAX_MENTION_MATCHES || (exact.length === 0 && truncated),
  };
}
