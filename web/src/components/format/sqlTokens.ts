/**
 * Minimal SQL lexer used only to prove that a formatter result means the same as its input.
 * It is deliberately independent of the formatting library: whitespace is dropped, word case is folded,
 * comment text is kept (with whitespace collapsed); everything else (strings, quoted identifiers,
 * dollar-quoted bodies, parameters, operators, numbers) is compared exactly.
 */

export type FormatDialect = "postgresql" | "clickhouse";

export type SqlTokenKind =
  | "word" | "number" | "string" | "quotedIdentifier" | "dollarQuoted" | "parameter" | "operator" | "symbol"
  | "lineComment" | "blockComment";

export interface SqlToken {
  kind: SqlTokenKind;
  /** Comparison value: lower-cased for words, whitespace-collapsed for comments, raw otherwise. */
  value: string;
  /** Offsets of the token in the lexed text. */
  start: number;
  end: number;
}

export interface LexResult {
  tokens: SqlToken[];
  /** Set when a string, quoted identifier, dollar-quoted body or block comment is not closed. */
  unterminated: string | null;
}

/** Multi-character operators; longest match wins. A formatter splitting one of these would change meaning. */
const MULTI_CHARACTER_OPERATORS = [
  "->>", "#>>", "!~*", "||/", "<->", "<=>", "&&&", "...",
  "::", "->", "#>", "@>", "<@", "<=", ">=", "<>", "!=", "||", "==", "<<", ">>", "&&", "?|", "?&", "@@", "~*", "!~",
  "#-", "|/", ":=", "=>", "**", "@?", "<&", "&>",
];

const WORD_START = /[A-Za-z_\u0080-\uffff]/;
const WORD_PART = /[\w$\u0080-\uffff]/;
const DIGIT = /[0-9]/;
const DOLLAR_QUOTE_OPENER = /^\$(?:[A-Za-z_\u0080-\uffff][\w\u0080-\uffff]*)?\$/;
const CLICKHOUSE_PARAMETER = /^\{\s*[A-Za-z_]\w*\s*:[^{}]*\}/;
const NUMBER_PATTERN = /^(?:\d+(?:\.\d+)?(?:[eE][+-]?\d+)?[A-Za-z_]*|\d+)/;

function isWhitespace(character: string): boolean {
  return /\s/.test(character);
}

/** Index just past a quoted run starting at `start` (the opening quote), honouring doubled quotes and optional backslash escapes. */
function skipQuoted(text: string, start: number, quote: string, backslashEscapes: boolean): number {
  let position = start + 1;
  while (position < text.length) {
    const character = text[position];
    if (backslashEscapes && character === "\\") { position += 2; continue; }
    if (character === quote) {
      if (text[position + 1] === quote) { position += 2; continue; }
      return position + 1;
    }
    position += 1;
  }
  return -1;
}

export function lexSql(text: string, dialect: FormatDialect): LexResult {
  const tokens: SqlToken[] = [];
  const isClickHouse = dialect === "clickhouse";
  let position = 0;
  let unterminated: string | null = null;
  const push = (kind: SqlTokenKind, value: string, start: number, end: number): void => {
    tokens.push({ kind, value, start, end });
  };

  while (position < text.length) {
    const character = text[position];
    const rest = () => text.slice(position);

    if (isWhitespace(character)) { position += 1; continue; }

    if (text.startsWith("--", position)) {
      let lineEnd = text.indexOf("\n", position);
      if (lineEnd < 0) lineEnd = text.length;
      push("lineComment", text.slice(position, lineEnd).trim(), position, lineEnd);
      position = lineEnd;
      continue;
    }

    if (text.startsWith("/*", position)) {
      // Postgres block comments nest; ClickHouse's do not.
      let depth = 1;
      let cursor = position + 2;
      while (cursor < text.length && depth > 0) {
        if (!isClickHouse && text.startsWith("/*", cursor)) { depth += 1; cursor += 2; }
        else if (text.startsWith("*/", cursor)) { depth -= 1; cursor += 2; }
        else cursor += 1;
      }
      if (depth > 0) { unterminated = "block comment"; push("blockComment", text.slice(position), position, text.length); position = text.length; continue; }
      push("blockComment", text.slice(position, cursor).replace(/\s+/g, " "), position, cursor);
      position = cursor;
      continue;
    }

    if (character === "'" || character === '"' || character === "`") {
      const previousToken = tokens.at(-1);
      const isEscapeString = character === "'" && !isClickHouse && previousToken?.kind === "word"
        && previousToken.end === position && /^[eE]$/.test(text.slice(previousToken.start, previousToken.end));
      const backslashEscapes = isClickHouse || isEscapeString;
      const end = skipQuoted(text, position, character, backslashEscapes);
      if (end < 0) {
        unterminated = character === "'" ? "string literal" : "quoted identifier";
        push(character === "'" ? "string" : "quotedIdentifier", text.slice(position), position, text.length);
        position = text.length;
        continue;
      }
      push(character === "'" ? "string" : "quotedIdentifier", text.slice(position, end), position, end);
      position = end;
      continue;
    }

    if (character === "$" && !isClickHouse) {
      const opener = DOLLAR_QUOTE_OPENER.exec(rest());
      if (opener) {
        const closeAt = text.indexOf(opener[0], position + opener[0].length);
        if (closeAt < 0) {
          unterminated = "dollar-quoted body";
          push("dollarQuoted", text.slice(position), position, text.length);
          position = text.length;
          continue;
        }
        const end = closeAt + opener[0].length;
        push("dollarQuoted", text.slice(position, end), position, end);
        position = end;
        continue;
      }
    }

    if (character === "$" && DIGIT.test(text[position + 1] ?? "")) {
      let end = position + 1;
      while (DIGIT.test(text[end] ?? "")) end += 1;
      push("parameter", text.slice(position, end), position, end);
      position = end;
      continue;
    }

    if (isClickHouse && character === "{") {
      const parameter = CLICKHOUSE_PARAMETER.exec(rest());
      if (parameter) {
        push("parameter", parameter[0], position, position + parameter[0].length);
        position += parameter[0].length;
        continue;
      }
    }

    if (character === ":" && !isClickHouse && text[position + 1] !== ":" && WORD_START.test(text[position + 1] ?? "")
      && text[position - 1] !== ":") {
      let end = position + 1;
      while (end < text.length && /[\w\u0080-\uffff]/.test(text[end])) end += 1;
      push("parameter", text.slice(position, end), position, end);
      position = end;
      continue;
    }

    if (WORD_START.test(character)) {
      let end = position + 1;
      while (end < text.length && WORD_PART.test(text[end])) end += 1;
      push("word", text.slice(position, end).toLowerCase(), position, end);
      position = end;
      continue;
    }

    if (DIGIT.test(character)) {
      const numberMatch = NUMBER_PATTERN.exec(rest());
      const length = numberMatch ? numberMatch[0].length : 1;
      push("number", text.slice(position, position + length).toLowerCase(), position, position + length);
      position += length;
      continue;
    }

    const multiCharacterOperator = MULTI_CHARACTER_OPERATORS.find((candidate) => text.startsWith(candidate, position));
    if (multiCharacterOperator) {
      push("operator", multiCharacterOperator, position, position + multiCharacterOperator.length);
      position += multiCharacterOperator.length;
      continue;
    }
    push("symbol", character, position, position + 1);
    position += 1;
  }
  return { tokens, unterminated };
}

export interface TokenComparison {
  equal: boolean;
  /** Human-readable description of the first difference. */
  reason?: string;
}

function describeToken(sqlToken: SqlToken | undefined): string {
  if (!sqlToken) return "end of text";
  const shown = sqlToken.value.length > 40 ? `${sqlToken.value.slice(0, 40)}…` : sqlToken.value;
  return `\`${shown}\``;
}

/** True when both token streams are the same ignoring whitespace layout and keyword/word case. */
export function compareTokenStreams(originalTokens: readonly SqlToken[], formattedTokens: readonly SqlToken[]): TokenComparison {
  const comparedLength = Math.min(originalTokens.length, formattedTokens.length);
  for (let tokenIndex = 0; tokenIndex < comparedLength; tokenIndex += 1) {
    const originalToken = originalTokens[tokenIndex];
    const formattedToken = formattedTokens[tokenIndex];
    if (originalToken.kind !== formattedToken.kind || originalToken.value !== formattedToken.value) {
      return { equal: false, reason: `token ${tokenIndex + 1}: ${describeToken(originalToken)} became ${describeToken(formattedToken)}` };
    }
  }
  if (originalTokens.length !== formattedTokens.length) {
    return {
      equal: false,
      reason: originalTokens.length > formattedTokens.length
        ? `the result lost ${describeToken(originalTokens[comparedLength])}`
        : `the result gained ${describeToken(formattedTokens[comparedLength])}`,
    };
  }
  return { equal: true };
}
