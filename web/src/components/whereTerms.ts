import type { SqlDialect } from "./columnFilters";

/**
 * The WHERE text is the only filter state of a grid. The column-filter popover edits it as text: it splits the text
 * into top-level AND terms, drops the terms that are about one column and appends the new one. Everything else in the
 * text is kept as the user typed it.
 */

/** Tick key of SQL NULL in a value list (a real value can never contain a NUL character in a database text). */
export const NULL_VALUE_KEY = "\u0000null";

export interface WhereTerm {
  /** The term as typed, trimmed. */
  text: string;
  /**
   * The text could not be split safely (a top-level OR, or unbalanced quotes/parentheses), so it is one block that is
   * never matched to a column. `wrapInParentheses`: a top-level OR needs parentheses before anything is ANDed to it.
   */
  isOpaque: boolean;
  wrapInParentheses: boolean;
}

interface KeywordPosition {
  keyword: "AND" | "OR";
  start: number;
  end: number;
}

interface ScanResult {
  keywords: KeywordPosition[];
  isBalanced: boolean;
  /** The text ends inside a `--` comment, so whatever is appended on the same line would be swallowed. */
  endsInLineComment: boolean;
  /** When the text starts with `(`: index of its matching `)`. */
  firstParenthesisClosesAt: number | null;
}

const WORD_CHARACTER = /[\p{L}\p{N}_$]/u;
const WORD_START = /[\p{L}_]/u;
const WHITESPACE = /\s/;

function isWordCharacter(character: string | undefined): boolean {
  return character !== undefined && WORD_CHARACTER.test(character);
}

/** Decodes a quoted token starting at `start` (the opening quote); the doubled quote is always an escape. */
function readQuoted(
  text: string, start: number, backslashEscapes: boolean,
): { value: string; end: number } | null {
  const quoteCharacter = text[start];
  let value = "";
  let position = start + 1;
  while (position < text.length) {
    const character = text[position];
    if (backslashEscapes && character === "\\") {
      if (position + 1 >= text.length) return null;
      const escaped = text[position + 1];
      value += escaped === "n" ? "\n" : escaped === "r" ? "\r" : escaped === "t" ? "\t" : escaped === "0" ? "\0"
        : escaped === "b" ? "\b" : escaped === "f" ? "\f" : escaped;
      position += 2;
    } else if (character === quoteCharacter) {
      if (text[position + 1] === quoteCharacter) {
        value += quoteCharacter;
        position += 2;
      } else {
        return { value, end: position + 1 };
      }
    } else {
      value += character;
      position += 1;
    }
  }
  return null;
}

/** An `E'…'` escape-string prefix: the `E` right before the quote at `quotePosition` and not part of a longer word. */
function isEscapeStringQuote(text: string, quotePosition: number): boolean {
  const prefix = text[quotePosition - 1];
  return (prefix === "E" || prefix === "e") && !isWordCharacter(text[quotePosition - 2]);
}

function backslashEscapesIn(quoteCharacter: string, text: string, quotePosition: number, dialect: SqlDialect): boolean {
  if (dialect === "clickhouse") return true;
  return quoteCharacter === "'" && isEscapeStringQuote(text, quotePosition);
}

/** Finds the top-level AND/OR keywords of a WHERE text, skipping strings, quoted names, `$$` bodies, comments and parentheses. */
function scanWhereText(text: string, dialect: SqlDialect): ScanResult {
  const keywords: KeywordPosition[] = [];
  let isBalanced = true;
  let endsInLineComment = false;
  let firstParenthesisClosesAt: number | null = null;
  let parenthesisDepth = 0;
  let caseDepth = 0;
  let betweenPending = 0;
  let position = 0;
  while (position < text.length) {
    const character = text[position];
    const nextCharacter = text[position + 1];
    if (character === "-" && nextCharacter === "-") {
      const lineEnd = text.indexOf("\n", position);
      if (lineEnd < 0) { endsInLineComment = true; position = text.length; } else position = lineEnd + 1;
    } else if (character === "/" && nextCharacter === "*") {
      let commentDepth = 1;
      position += 2;
      while (position < text.length && commentDepth > 0) {
        if (text[position] === "/" && text[position + 1] === "*") { commentDepth += 1; position += 2; }
        else if (text[position] === "*" && text[position + 1] === "/") { commentDepth -= 1; position += 2; }
        else position += 1;
      }
      if (commentDepth > 0) isBalanced = false;
    } else if (character === "'" || character === '"' || (character === "`" && dialect === "clickhouse")) {
      const quoted = readQuoted(text, position, backslashEscapesIn(character, text, position, dialect));
      if (quoted === null) { isBalanced = false; position = text.length; } else position = quoted.end;
    } else if (character === "$" && !isWordCharacter(text[position - 1])) {
      const tagMatch = /^\$(?:[\p{L}_][\p{L}\p{N}_]*)?\$/u.exec(text.slice(position));
      if (tagMatch) {
        const closingAt = text.indexOf(tagMatch[0], position + tagMatch[0].length);
        if (closingAt < 0) { isBalanced = false; position = text.length; } else position = closingAt + tagMatch[0].length;
      } else {
        position += 1;
      }
    } else if (character === "(") {
      parenthesisDepth += 1;
      position += 1;
    } else if (character === ")") {
      parenthesisDepth -= 1;
      if (parenthesisDepth < 0) { isBalanced = false; parenthesisDepth = 0; }
      else if (parenthesisDepth === 0 && firstParenthesisClosesAt === null && text[0] === "(") firstParenthesisClosesAt = position;
      position += 1;
    } else if (isWordCharacter(character)) {
      const wordStart = position;
      while (position < text.length && isWordCharacter(text[position])) position += 1;
      const word = text.slice(wordStart, position);
      if (parenthesisDepth === 0 && WORD_START.test(word[0]) && !isWordCharacter(text[wordStart - 1])) {
        const upperWord = word.toUpperCase();
        if (upperWord === "CASE") caseDepth += 1;
        else if (upperWord === "END") caseDepth = Math.max(0, caseDepth - 1);
        else if (caseDepth === 0 && upperWord === "BETWEEN") betweenPending += 1;
        else if (caseDepth === 0 && upperWord === "AND") {
          if (betweenPending > 0) betweenPending -= 1;
          else keywords.push({ keyword: "AND", start: wordStart, end: position });
        } else if (caseDepth === 0 && upperWord === "OR") {
          keywords.push({ keyword: "OR", start: wordStart, end: position });
        }
      }
    } else {
      position += 1;
    }
  }
  if (parenthesisDepth !== 0) isBalanced = false;
  return { keywords, isBalanced, endsInLineComment, firstParenthesisClosesAt };
}

function splitAtKeyword(text: string, scan: ScanResult, keyword: "AND" | "OR"): string[] {
  const parts: string[] = [];
  let partStart = 0;
  for (const keywordPosition of scan.keywords) {
    if (keywordPosition.keyword !== keyword) continue;
    parts.push(text.slice(partStart, keywordPosition.start).trim());
    partStart = keywordPosition.end;
  }
  parts.push(text.slice(partStart).trim());
  return parts;
}

/**
 * The top-level AND terms of a WHERE text, each trimmed (an empty entry is a dangling AND). A text with a top-level OR
 * or unbalanced quotes/parentheses is one opaque term. Empty text has no terms.
 */
export function splitWhereTerms(whereText: string, dialect: SqlDialect): WhereTerm[] {
  const text = whereText.trim();
  if (text === "") return [];
  const scan = scanWhereText(text, dialect);
  const hasTopLevelOr = scan.keywords.some((keywordPosition) => keywordPosition.keyword === "OR");
  if (!scan.isBalanced || hasTopLevelOr) return [{ text, isOpaque: true, wrapInParentheses: scan.isBalanced && hasTopLevelOr }];
  return splitAtKeyword(text, scan, "AND").map((termText) => ({ text: termText, isOpaque: false, wrapInParentheses: false }));
}

// ---- recognising "term about a column" -----------------------------------------------------------------------

const COLUMN_OPERATOR_PATTERN =
  /^(?:IS\s+NOT\s+NULL|IS\s+NULL|NOT\s+IN|NOT\s+ILIKE|NOT\s+LIKE|IN|ILIKE|LIKE)(?![\p{L}\p{N}_$])|^(?:<>|!=|<=|>=|=|<|>)/iu;

type ColumnOperator = "=" | "IN" | "IS NULL" | "other";

interface ColumnComparison {
  operator: ColumnOperator;
  /** Text after the operator. */
  rest: string;
}

function skipWhitespace(text: string, position: number): number {
  let nextPosition = position;
  while (nextPosition < text.length && WHITESPACE.test(text[nextPosition])) nextPosition += 1;
  return nextPosition;
}

/** A column name at `position`: quoted (`"x"`, `` `x` `` on ClickHouse) or bare. */
function readIdentifier(text: string, position: number, dialect: SqlDialect): { name: string; end: number; isBare: boolean } | null {
  const character = text[position];
  if (character === '"' || (character === "`" && dialect === "clickhouse")) {
    const quoted = readQuoted(text, position, dialect === "clickhouse");
    return quoted === null ? null : { name: quoted.value, end: quoted.end, isBare: false };
  }
  const bareMatch = /^[\p{L}_][\p{L}\p{N}_$]*/u.exec(text.slice(position));
  return bareMatch ? { name: bareMatch[0], end: position + bareMatch[0].length, isBare: true } : null;
}

/**
 * `<column> <operator> …` where the left side is the column (bare or quoted, any case; optionally `::type` cast or
 * wrapped in `toString(…)`, which is how contains/starts-with filters are written) and the operator is one a filter
 * generates. `null` when the text is anything else.
 */
function matchColumnComparison(termText: string, columnName: string, dialect: SqlDialect): ColumnComparison | null {
  let position = skipWhitespace(termText, 0);
  let identifier = readIdentifier(termText, position, dialect);
  if (identifier === null) return null;
  let isWrappedInToString = false;
  if (identifier.isBare && identifier.name.toLowerCase() === "tostring" && termText[skipWhitespace(termText, identifier.end)] === "(") {
    position = skipWhitespace(termText, skipWhitespace(termText, identifier.end) + 1);
    identifier = readIdentifier(termText, position, dialect);
    if (identifier === null) return null;
    isWrappedInToString = true;
  }
  if (identifier.name.toLowerCase() !== columnName.toLowerCase()) return null;
  position = skipWhitespace(termText, identifier.end);
  if (isWrappedInToString) {
    if (termText[position] !== ")") return null;
    position = skipWhitespace(termText, position + 1);
  }
  const castMatch = /^::\s*[\p{L}_][\p{L}\p{N}_]*/u.exec(termText.slice(position));
  if (castMatch) position = skipWhitespace(termText, position + castMatch[0].length);
  const operatorMatch = COLUMN_OPERATOR_PATTERN.exec(termText.slice(position));
  if (operatorMatch === null) return null;
  const operatorText = operatorMatch[0].toUpperCase().replace(/\s+/g, " ");
  const operator: ColumnOperator = operatorText === "=" ? "=" : operatorText === "IN" ? "IN" : operatorText === "IS NULL" ? "IS NULL" : "other";
  return { operator, rest: termText.slice(position + operatorMatch[0].length) };
}

/** Strips parentheses that enclose the whole text: `((a))` → `a`. */
function withoutEnclosingParentheses(text: string, dialect: SqlDialect): string {
  let current = text.trim();
  for (;;) {
    if (!current.startsWith("(") || !current.endsWith(")")) return current;
    const scan = scanWhereText(current, dialect);
    if (scan.firstParenthesisClosesAt !== current.length - 1) return current;
    current = current.slice(1, -1).trim();
  }
}

/**
 * The comparisons that make up a non-opaque term, when every one of them is about `columnName`: the plain form
 * (`col = 1`) or the parenthesized alternatives of a value list that includes NULL (`(col IN (…) OR col IS NULL)`).
 */
function columnComparisonsOf(term: WhereTerm, columnName: string, dialect: SqlDialect): ColumnComparison[] | null {
  if (term.isOpaque || term.text === "") return null;
  const innerText = withoutEnclosingParentheses(term.text, dialect);
  const scan = scanWhereText(innerText, dialect);
  if (!scan.isBalanced || scan.keywords.some((keywordPosition) => keywordPosition.keyword === "AND")) return null;
  const alternatives = splitAtKeyword(innerText, scan, "OR");
  if (alternatives.length > 1 && innerText === term.text) return null; // a top-level OR is never a single term
  const comparisons: ColumnComparison[] = [];
  for (const alternative of alternatives) {
    const comparison = matchColumnComparison(alternative, columnName, dialect);
    if (comparison === null) return null;
    comparisons.push(comparison);
  }
  return comparisons;
}

export function isTermAboutColumn(term: WhereTerm, columnName: string, dialect: SqlDialect): boolean {
  return columnComparisonsOf(term, columnName, dialect) !== null;
}

/** Whether the WHERE text has a top-level term about the column (the funnel highlight). */
export function hasColumnTerm(whereTerms: readonly WhereTerm[], columnName: string, dialect: SqlDialect): boolean {
  return whereTerms.some((term) => isTermAboutColumn(term, columnName, dialect));
}

// ---- editing --------------------------------------------------------------------------------------------------

function joinSeparator(previousText: string, dialect: SqlDialect): string {
  // a `--` comment at the end of a term would swallow the AND that follows on the same line
  return scanWhereText(previousText, dialect).endsInLineComment ? "\nAND " : " AND ";
}

function joinTexts(texts: readonly string[], dialect: SqlDialect): string {
  return texts.reduce((joined, text, index) => (index === 0 ? text : `${joined}${joinSeparator(joined, dialect)}${text}`), "");
}

/**
 * Replaces everything the WHERE text says about `columnName` by `newTerm` (appended with AND), or just removes it
 * when `newTerm` is null. Other terms keep their text; they are joined with ` AND `. When nothing was removed the
 * existing text is left byte for byte and the term is appended.
 */
export function replaceColumnTerms(whereText: string, columnName: string, newTerm: string | null, dialect: SqlDialect): string {
  const terms = splitWhereTerms(whereText, dialect);
  const keptTerms = terms.filter((term) => term.text !== "" && !isTermAboutColumn(term, columnName, dialect));
  const changedTerms = keptTerms.length !== terms.length;
  if (!changedTerms) {
    return newTerm === null ? whereText : appendWhereTerm(whereText, newTerm, dialect);
  }
  const texts = keptTerms.map((term) => (term.wrapInParentheses && (keptTerms.length > 1 || newTerm !== null) ? `(${term.text})` : term.text));
  if (newTerm !== null) texts.push(newTerm);
  return joinTexts(texts, dialect);
}

/** `whereText AND term`; a text with a top-level OR is parenthesized first. Used by migration and foreign-key navigation. */
export function appendWhereTerm(whereText: string, term: string, dialect: SqlDialect): string {
  const terms = splitWhereTerms(whereText, dialect);
  if (terms.length === 0) return term;
  const existingText = terms.length === 1 && terms[0].wrapInParentheses ? `(${terms[0].text})` : whereText.trim();
  return `${existingText}${joinSeparator(existingText, dialect)}${term}`;
}

// ---- reading values back ---------------------------------------------------------------------------------------

/** A literal at `position`: its value text (NULL → `NULL_VALUE_KEY`), or `null` when it is not a plain literal. */
function readLiteral(text: string, startPosition: number, dialect: SqlDialect): { key: string; end: number } | null {
  const position = skipWhitespace(text, startPosition);
  const character = text[position];
  if (character === "'") {
    const quoted = readQuoted(text, position, dialect === "clickhouse");
    return quoted === null ? null : { key: quoted.value, end: quoted.end };
  }
  if ((character === "E" || character === "e") && text[position + 1] === "'" && dialect === "postgres") {
    const quoted = readQuoted(text, position + 1, true);
    return quoted === null ? null : { key: quoted.value, end: quoted.end };
  }
  const wordMatch = /^(?:null|true|false)(?![\p{L}\p{N}_$])/iu.exec(text.slice(position));
  if (wordMatch) {
    const word = wordMatch[0].toLowerCase();
    return { key: word === "null" ? NULL_VALUE_KEY : word, end: position + wordMatch[0].length };
  }
  const numberMatch = /^-?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?(?![\p{L}\p{N}_$.])/u.exec(text.slice(position));
  if (numberMatch) return { key: numberMatch[0], end: position + numberMatch[0].length };
  return null;
}

function valueKeysOfComparison(comparison: ColumnComparison, dialect: SqlDialect): string[] | null {
  if (comparison.operator === "IS NULL") return comparison.rest.trim() === "" ? [NULL_VALUE_KEY] : null;
  if (comparison.operator === "=") {
    const literal = readLiteral(comparison.rest, 0, dialect);
    return literal !== null && comparison.rest.slice(literal.end).trim() === "" ? [literal.key] : null;
  }
  if (comparison.operator !== "IN") return null;
  let position = skipWhitespace(comparison.rest, 0);
  if (comparison.rest[position] !== "(") return null;
  const keys: string[] = [];
  position += 1;
  for (;;) {
    const literal = readLiteral(comparison.rest, position, dialect);
    if (literal === null) return null;
    keys.push(literal.key);
    position = skipWhitespace(comparison.rest, literal.end);
    if (comparison.rest[position] === ",") { position += 1; continue; }
    if (comparison.rest[position] !== ")") return null;
    return comparison.rest.slice(position + 1).trim() === "" ? keys : null;
  }
}

/**
 * The values selected by the column's single `=` / `IN (…)` term (or `(col IN (…) OR col IS NULL)`) as value texts,
 * with `NULL_VALUE_KEY` for NULL; `null` when there is no such term or it is anything else (several terms, ranges, LIKE…).
 */
export function checkedValueKeys(whereTerms: readonly WhereTerm[], columnName: string, dialect: SqlDialect): string[] | null {
  const columnTerms = whereTerms.filter((term) => isTermAboutColumn(term, columnName, dialect));
  if (columnTerms.length !== 1) return null;
  const comparisons = columnComparisonsOf(columnTerms[0], columnName, dialect);
  if (comparisons === null) return null;
  const keys: string[] = [];
  for (const comparison of comparisons) {
    const comparisonKeys = valueKeysOfComparison(comparison, dialect);
    if (comparisonKeys === null) return null;
    keys.push(...comparisonKeys);
  }
  return keys;
}
