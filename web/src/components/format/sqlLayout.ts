/**
 * dbpad's own SQL layout engine. The expected output comes from DataGrip's command-line formatter (see
 * golden/README.md). It works on the token stream of `sqlTokens.ts`: it never rewrites a token, it only decides
 * whitespace and the case of words it recognises as keywords in keyword position. The caller (`formatSql.ts`)
 * verifies the result token by token.
 */
import { lexSql, type FormatDialect, type SqlToken } from "./sqlTokens";
import {
  DEFAULT_FORMAT_SETTINGS, MAX_KEPT_BLANK_LINES, type FormatSettings, type KeywordCaseSetting,
} from "./formatSettings";
import {
  ALTER_ACTION_WORDS, ALWAYS_KEYWORDS, BEFORE_UNARY_WORDS, CLICKHOUSE_FROM_WORDS, CONSTRAINT_START_WORDS, DDL_KEYWORDS,
  GENERIC_LEADING_KEYWORDS, INTERVAL_UNITS, JOIN_HEAD_WORDS, POSTGRES_BUILTIN_FUNCTIONS, POSTGRES_VALUE_KEYWORDS,
  SPACE_BEFORE_PAREN_WORDS, TABLE_LEVEL_ENTRY_WORDS,
} from "./sqlKeywords";

const MAX_LINE_WIDTH = 120;
const SELECT_ITEM_COLUMN = "SELECT ".length;
const JOIN_INDENT = 9;

interface LayoutToken {
  kind: SqlToken["kind"];
  text: string;
  lower: string;
  spaceBefore: boolean;
  newlineBefore: boolean;
  /** Set for the `(` of `REFERENCES tbl (cols)` and similar, where DataGrip puts a space. */
  forceSpaceBeforeParen?: boolean;
}

interface LayoutContext {
  isClickHouse: boolean;
  keywordCase: KeywordCaseSetting;
  indentUnit: string;
  linesBetweenStatements: number;
}

type Tokens = readonly LayoutToken[];

/** Thrown while building a single-line subquery that turns out not to fit that shape. */
class NotCompactError extends Error {}

interface ExpressionOptions {
  /** Words (lower case) that are keywords everywhere in this expression. */
  extraKeywords?: ReadonlySet<string>;
  /** Build a single-line text; nested subqueries and CASE never break. */
  compactOnly?: boolean;
  /** Render CASE … END on one line (set while measuring / rendering the inline form). */
  inlineCase?: boolean;
}

function spaces(count: number): string {
  return " ".repeat(Math.max(0, count));
}

function toLayoutTokens(sqlText: string, dialect: FormatDialect): LayoutToken[] {
  const lexed = lexSql(sqlText, dialect).tokens;
  return lexed.map((sqlToken, tokenIndex) => {
    const gapStart = tokenIndex === 0 ? 0 : lexed[tokenIndex - 1].end;
    const gap = sqlText.slice(gapStart, sqlToken.start);
    return {
      kind: sqlToken.kind,
      text: sqlText.slice(sqlToken.start, sqlToken.end),
      lower: sqlToken.value,
      spaceBefore: gap.length > 0,
      newlineBefore: gap.includes("\n"),
    };
  });
}

function casedText(token: LayoutToken, context: LayoutContext): string {
  if (context.keywordCase === "upper") return token.text.toUpperCase();
  if (context.keywordCase === "lower") return token.text.toLowerCase();
  return token.text;
}

function joinCased(tokens: Tokens, context: LayoutContext): string {
  return tokens.map((token) => casedText(token, context)).join(" ");
}

function isWord(token: LayoutToken | undefined, word?: string): boolean {
  return token !== undefined && token.kind === "word" && (word === undefined || token.lower === word);
}

function isComment(token: LayoutToken): boolean {
  return token.kind === "lineComment" || token.kind === "blockComment";
}

function isOpen(token: LayoutToken | undefined): boolean {
  return token !== undefined && token.kind === "symbol" && (token.text === "(" || token.text === "[" || token.text === "{");
}

function isClose(token: LayoutToken | undefined): boolean {
  return token !== undefined && token.kind === "symbol" && (token.text === ")" || token.text === "]" || token.text === "}");
}

/** Index of the parenthesis closing the one at `openIndex`, or -1. */
function matchingClose(tokens: Tokens, openIndex: number): number {
  let depth = 0;
  for (let tokenIndex = openIndex; tokenIndex < tokens.length; tokenIndex += 1) {
    if (isOpen(tokens[tokenIndex])) depth += 1;
    else if (isClose(tokens[tokenIndex])) {
      depth -= 1;
      if (depth === 0) return tokenIndex;
    }
  }
  return -1;
}

function startsSubquery(tokens: Tokens, openIndex: number): boolean {
  const open = tokens[openIndex];
  const next = tokens[openIndex + 1];
  return open.text === "(" && next !== undefined && (isWord(next, "select") || isWord(next, "with"));
}

/** Calls `visit` with the depth-0 view of the tokens: depth is the nesting of brackets before the token. */
function depthZeroIndexes(tokens: Tokens): number[] {
  const indexes: number[] = [];
  let depth = 0;
  for (let tokenIndex = 0; tokenIndex < tokens.length; tokenIndex += 1) {
    const token = tokens[tokenIndex];
    if (isClose(token)) depth -= 1;
    if (depth === 0) indexes.push(tokenIndex);
    if (isOpen(token)) depth += 1;
  }
  return indexes;
}

/** Splits on commas at bracket depth 0. */
function splitOnCommas(tokens: Tokens): LayoutToken[][] {
  const parts: LayoutToken[][] = [[]];
  let depth = 0;
  for (const token of tokens) {
    if (isOpen(token)) depth += 1;
    else if (isClose(token)) depth -= 1;
    if (depth === 0 && token.kind === "symbol" && token.text === ",") parts.push([]);
    else parts[parts.length - 1].push(token);
  }
  return parts;
}

// ---------------------------------------------------------------------------------------------------------------------
// Expression rendering (one logical line, nested subqueries / long CASE can span lines)
// ---------------------------------------------------------------------------------------------------------------------

function isBinaryOperatorToken(token: LayoutToken): boolean {
  if (token.kind === "operator") return token.text !== "::";
  return token.kind === "symbol" && "=<>+-*/%^&|~!@#?".includes(token.text);
}

function parenNeedsSpace(previous: LayoutToken, parenToken: LayoutToken): boolean {
  if (parenToken.forceSpaceBeforeParen) return true;
  if (isClose(previous)) return false;
  if (previous.kind === "word") return SPACE_BEFORE_PAREN_WORDS.has(previous.lower);
  return true;
}

interface RenderState {
  output: string;
  startColumn: number;
  previous: LayoutToken | undefined;
  beforePrevious: LayoutToken | undefined;
  previousWasUnary: boolean;
  pendingBreak: boolean;
  caseDepth: number;
}

function currentColumn(state: RenderState): number {
  const lastNewline = state.output.lastIndexOf("\n");
  return lastNewline < 0 ? state.startColumn + state.output.length : state.output.length - lastNewline - 1;
}

function needsSpace(state: RenderState, current: LayoutToken): boolean {
  const previous = state.previous;
  if (!previous) return false;
  if (current.kind === "symbol" && (current.text === "," || current.text === ")" || current.text === "]" || current.text === ";")) return false;
  if (previous.kind === "symbol" && (previous.text === "(" || previous.text === "[")) return false;
  if (current.text === "." && current.kind === "symbol") return false;
  if (previous.text === "." && previous.kind === "symbol") return false;
  if (current.text === "::" || previous.text === "::") return false;
  // E'…', X'…', B'…', N'…': a prefix letter glued to its string must stay glued (it changes how the string is read)
  if (current.kind === "string" && previous.kind === "word" && !current.spaceBefore) return false;
  if (current.kind === "symbol" && current.text === "(") return parenNeedsSpace(previous, current);
  if (current.kind === "symbol" && current.text === "[") return !(previous.kind === "word" || isClose(previous));
  if (previous.kind === "symbol" && previous.text === ",") return true;
  if (state.previousWasUnary) return false;
  return true;
}

function isUnaryPosition(beforePrevious: LayoutToken | undefined): boolean {
  if (!beforePrevious) return true;
  if (isOpen(beforePrevious)) return true;
  if (beforePrevious.kind === "symbol" && beforePrevious.text === ",") return true;
  if (beforePrevious.kind === "word") return BEFORE_UNARY_WORDS.has(beforePrevious.lower);
  return isBinaryOperatorToken(beforePrevious);
}

function isWildcardStar(previous: LayoutToken | undefined): boolean {
  if (!previous) return true;
  if (isOpen(previous)) return true;
  if (previous.kind === "symbol" && (previous.text === "," || previous.text === ".")) return true;
  return previous.kind === "word" && (previous.lower === "select" || previous.lower === "distinct");
}

function isFunctionCall(tokens: Tokens, tokenIndex: number): boolean {
  const next = tokens[tokenIndex + 1];
  return next !== undefined && next.kind === "symbol" && next.text === "(" && !next.spaceBefore;
}

function decideKeyword(
  tokens: Tokens, tokenIndex: number, state: RenderState, context: LayoutContext, options: ExpressionOptions,
): boolean {
  const token = tokens[tokenIndex];
  const word = token.lower;
  const previous = tokens[tokenIndex - 1];
  const next = tokens[tokenIndex + 1];
  if (previous && previous.kind === "symbol" && previous.text === ".") return false;
  const call = isFunctionCall(tokens, tokenIndex);
  if (options.extraKeywords?.has(word)) return true;
  if (word === "case") return !call;
  if (state.caseDepth > 0 && (word === "when" || word === "then" || word === "else" || word === "end")) return true;
  if (ALWAYS_KEYWORDS.has(word)) return true;
  if ((word === "order" || word === "group" || word === "partition") && isWord(next, "by")) return true;
  if (word === "interval") return next !== undefined && (next.kind === "number" || next.kind === "string");
  if (INTERVAL_UNITS.has(word) && previous && (previous.kind === "number" || previous.kind === "string") && isWord(tokens[tokenIndex - 2], "interval")) return true;
  if ((word === "first" || word === "last") && isWord(previous, "nulls")) return true;
  if ((word === "rows" || word === "range" || word === "groups") && next !== undefined && ["between", "unbounded", "current"].includes(next.lower)) return true;
  if (word === "current" && isWord(next, "row")) return true;
  if (word === "row" && isWord(previous, "current")) return true;
  if (word === "from" || word === "for") return !call;
  if (word === "key" && previous !== undefined && (isWord(previous, "primary") || isWord(previous, "foreign"))) return true;
  if (word === "conflict" && isWord(previous, "on")) return true;
  if ((word === "delete" || word === "update") && isWord(previous, "on")) return true;
  if (word === "to" && isWord(previous, "similar")) return true;
  if (word === "global" && next !== undefined && (next.lower === "in" || next.lower === "not")) return true;
  if (!context.isClickHouse) {
    if (call && POSTGRES_BUILTIN_FUNCTIONS.has(word)) return true;
    if (!call && POSTGRES_VALUE_KEYWORDS.has(word)) return true;
  }
  return false;
}

function matchingEnd(tokens: Tokens, caseIndex: number): number {
  let depth = 0;
  for (let tokenIndex = caseIndex; tokenIndex < tokens.length; tokenIndex += 1) {
    if (isWord(tokens[tokenIndex], "case") && !isFunctionCall(tokens, tokenIndex)) depth += 1;
    else if (isWord(tokens[tokenIndex], "end")) {
      depth -= 1;
      if (depth === 0) return tokenIndex;
    }
  }
  return -1;
}

/** Splits `CASE [operand] WHEN … THEN … ELSE … END` into its pieces (operand/WHEN runs/ELSE run), nesting-aware. */
function splitCasePieces(caseTokens: Tokens): LayoutToken[][] {
  const pieces: LayoutToken[][] = [[]];
  let depth = 0;
  let nestedCases = 0;
  for (let tokenIndex = 1; tokenIndex < caseTokens.length - 1; tokenIndex += 1) {
    const token = caseTokens[tokenIndex];
    if (isOpen(token)) depth += 1;
    else if (isClose(token)) depth -= 1;
    if (isWord(token, "case") && !isFunctionCall(caseTokens, tokenIndex)) nestedCases += 1;
    if (isWord(token, "end") && nestedCases > 0) nestedCases -= 1;
    const startsPiece = depth === 0 && nestedCases === 0 && (isWord(token, "when") || isWord(token, "else"));
    if (startsPiece) pieces.push([]);
    pieces[pieces.length - 1].push(token);
  }
  return pieces;
}

function renderExpression(tokens: Tokens, context: LayoutContext, startColumn: number, options: ExpressionOptions = {}): string {
  const state: RenderState = {
    output: "", startColumn, previous: undefined, beforePrevious: undefined, previousWasUnary: false, pendingBreak: false,
    caseDepth: 0,
  };
  const emit = (token: LayoutToken, text: string): void => {
    if (state.pendingBreak) {
      state.output += `\n${spaces(startColumn)}`;
      state.pendingBreak = false;
    } else if (needsSpace(state, token)) state.output += " ";
    state.output += text;
    const unary = token.kind === "symbol" && (token.text === "-" || token.text === "+") && isUnaryPosition(state.previous);
    state.beforePrevious = state.previous;
    state.previous = token;
    state.previousWasUnary = unary;
  };

  for (let tokenIndex = 0; tokenIndex < tokens.length; tokenIndex += 1) {
    const token = tokens[tokenIndex];
    if (token.kind === "lineComment") {
      if (state.output) state.output += " ";
      state.output += token.text;
      state.pendingBreak = true;
      continue;
    }
    if (token.kind === "blockComment") {
      emit(token, token.text);
      continue;
    }
    if (token.kind === "symbol" && token.text === "(" && startsSubquery(tokens, tokenIndex)) {
      const closeIndex = matchingClose(tokens, tokenIndex);
      if (closeIndex > 0) {
        emit(token, "(");
        const innerTokens = tokens.slice(tokenIndex + 1, closeIndex);
        const subqueryColumn = currentColumn(state);
        state.output += renderSubquery(innerTokens, context, subqueryColumn, options.compactOnly === true);
        state.output += ")";
        state.previous = tokens[closeIndex];
        state.previousWasUnary = false;
        tokenIndex = closeIndex;
        continue;
      }
    }
    if (isWord(token, "case") && !isFunctionCall(tokens, tokenIndex) && !options.inlineCase) {
      const endIndex = matchingEnd(tokens, tokenIndex);
      if (endIndex > tokenIndex) {
        const caseTokens = tokens.slice(tokenIndex, endIndex + 1);
        let inlineText: string | null = null;
        try {
          inlineText = renderCaseInline(caseTokens, context, options);
        } catch (error) {
          if (!(error instanceof NotCompactError) || options.compactOnly) throw error;
        }
        const spacer = needsSpace(state, token) ? 1 : 0;
        const fits = inlineText !== null && (options.compactOnly === true || currentColumn(state) + spacer + inlineText.length <= MAX_LINE_WIDTH);
        const caseText = fits && inlineText !== null ? inlineText : renderCaseExpanded(caseTokens, context, currentColumn(state) + spacer, options);
        emit(token, caseText);
        state.previous = tokens[endIndex];
        tokenIndex = endIndex;
        continue;
      }
    }
    if (token.kind === "word") {
      const keyword = decideKeyword(tokens, tokenIndex, state, context, options);
      if (keyword && token.lower === "case") state.caseDepth += 1;
      if (keyword && token.lower === "end" && state.caseDepth > 0) state.caseDepth -= 1;
      emit(token, keyword ? casedText(token, context) : token.text);
      continue;
    }
    if (token.kind === "symbol" && token.text === "*" && isWildcardStar(state.previous)) {
      emit(token, "*");
      state.previousWasUnary = false;
      continue;
    }
    emit(token, token.text);
  }
  return state.output;
}

function renderCaseInline(caseTokens: Tokens, context: LayoutContext, options: ExpressionOptions): string {
  return renderExpression(caseTokens, context, 0, {
    ...options, compactOnly: true, inlineCase: true, extraKeywords: new Set([...(options.extraKeywords ?? []), "case", "when", "then", "else", "end"]),
  });
}

function renderCaseExpanded(caseTokens: Tokens, context: LayoutContext, column: number, options: ExpressionOptions): string {
  const pieces = splitCasePieces(caseTokens);
  const extraKeywords = new Set([...(options.extraKeywords ?? []), "when", "then", "else", "end"]);
  const pieceColumn = column + 4;
  const caseWord = casedText(caseTokens[0], context);
  const lines: string[] = [];
  const operandText = pieces[0].length > 0 ? ` ${renderExpression(pieces[0], context, column + 5, { ...options, extraKeywords })}` : "";
  lines.push(`${caseWord}${operandText}`);
  for (let pieceIndex = 1; pieceIndex < pieces.length; pieceIndex += 1) {
    lines.push(`${spaces(pieceColumn)}${renderExpression(pieces[pieceIndex], context, pieceColumn, { ...options, extraKeywords })}`);
  }
  lines[lines.length - 1] += ` ${casedText(caseTokens[caseTokens.length - 1], context)}`;
  return lines.join("\n");
}

// ---------------------------------------------------------------------------------------------------------------------
// Queries
// ---------------------------------------------------------------------------------------------------------------------

type QueryKind = "query" | "update" | "delete";

interface Clause {
  /** Lower-case head words, e.g. ["group", "by"]. */
  headWords: string[];
  headTokens: LayoutToken[];
  body: LayoutToken[];
}

function clauseHeadLength(tokens: Tokens, tokenIndex: number, kind: QueryKind, clauses: Clause[], isClickHouse: boolean): number {
  const token = tokens[tokenIndex];
  if (token.kind !== "word") return 0;
  const word = token.lower;
  const next = tokens[tokenIndex + 1];
  const previous = tokens[tokenIndex - 1];
  const lastHead = clauses.length > 0 ? clauses[clauses.length - 1].headWords[0] : "";
  const afterOperator = previous !== undefined && (previous.kind === "operator" || (previous.kind === "symbol" && ",.=".includes(previous.text)));
  switch (word) {
    case "with": return tokenIndex === 0 ? 1 : 0;
    case "select": return 1;
    case "from": return isWord(previous, "distinct") ? 0 : 1;
    case "where": case "having": case "window": case "qualify": case "returning": return 1;
    case "group": case "order": return isWord(next, "by") ? 2 : 0;
    case "limit": return 1;
    case "offset": return lastHead === "limit" ? 0 : 1;
    case "fetch": return lastHead === "limit" || lastHead === "offset" ? 0 : 1;
    case "for": return next !== undefined && ["update", "share", "no", "key"].includes(next.lower) ? 1 : 0;
    case "union": case "except": case "intersect":
      return next !== undefined && (next.lower === "all" || next.lower === "distinct") ? 2 : 1;
    case "on": return isWord(next, "conflict") ? 2 : 0;
    case "values": return tokenIndex === 0 ? 1 : 0;
    case "update": return tokenIndex === 0 && kind === "update" ? 1 : 0;
    case "delete": return tokenIndex === 0 && kind === "delete" ? 1 : 0;
    case "set": return kind === "update" && lastHead === "update" ? 1 : 0;
    case "settings":
      return isClickHouse && clauses.length > 0 && lastHead !== "select" && !afterOperator && next !== undefined && next.kind === "word"
        && tokens[tokenIndex + 2]?.text === "=" ? 1 : 0;
    case "format":
      return isClickHouse && clauses.length > 0 && lastHead !== "select" && !afterOperator && next !== undefined
        && (next.kind === "word" || next.kind === "string") && tokenIndex + 2 >= tokens.length ? 1 : 0;
    default: return 0;
  }
}

function splitClauses(tokens: Tokens, kind: QueryKind, isClickHouse: boolean): Clause[] {
  const clauses: Clause[] = [];
  let depth = 0;
  for (let tokenIndex = 0; tokenIndex < tokens.length; tokenIndex += 1) {
    const token = tokens[tokenIndex];
    if (isClose(token)) depth -= 1;
    const headLength = depth === 0 ? clauseHeadLength(tokens, tokenIndex, kind, clauses, isClickHouse) : 0;
    if (headLength > 0) {
      const headTokens = tokens.slice(tokenIndex, tokenIndex + headLength);
      clauses.push({ headWords: headTokens.map((headToken) => headToken.lower), headTokens, body: [] });
      tokenIndex += headLength - 1;
      continue;
    }
    if (isOpen(token)) depth += 1;
    if (clauses.length === 0) clauses.push({ headWords: [], headTokens: [], body: [] });
    clauses[clauses.length - 1].body.push(token);
  }
  return clauses;
}

function hasDepthZeroJoin(tokens: Tokens): boolean {
  return depthZeroIndexes(tokens).some((tokenIndex) => isWord(tokens[tokenIndex], "join"));
}

/** Single-line text of a query, or null when the query needs the expanded layout (joins, comments, …). */
function compactQuery(tokens: Tokens, context: LayoutContext, kind: QueryKind = "query"): string | null {
  if (tokens.some((token) => token.kind === "lineComment")) return null;
  const clauses = splitClauses(tokens, kind, context.isClickHouse);
  if (clauses.some((clause) => clause.headWords.length === 0 && clause.body.length > 0)) return null;
  try {
    const parts: string[] = [];
    for (const clause of clauses) {
      if (clause.headWords.length === 0) continue;
      if (clause.headWords[0] === "from" && hasDepthZeroJoin(clause.body)) return null;
      const headText = joinCased(clause.headTokens, context);
      const bodyText = renderClauseBodyInline(clause, context, 0, true);
      parts.push(bodyText ? `${headText} ${bodyText}` : headText);
    }
    return parts.join(" ");
  } catch (error) {
    if (error instanceof NotCompactError) return null;
    throw error;
  }
}

function renderSubquery(innerTokens: Tokens, context: LayoutContext, column: number, compactOnly: boolean): string {
  const compact = compactQuery(innerTokens, context);
  if (compactOnly) {
    if (compact === null) throw new NotCompactError();
    return compact;
  }
  if (compact !== null && column + compact.length + 1 <= MAX_LINE_WIDTH) return compact;
  return formatQueryLines(innerTokens, context, column, "query").join("\n");
}

function clauseExtraKeywords(clause: Clause, context: LayoutContext): ReadonlySet<string> | undefined {
  const head = clause.headWords[0];
  if (head === "limit" || head === "offset" || head === "fetch") return new Set(["offset", "fetch", "first", "next", "rows", "only", "row"]);
  if (head === "from" && context.isClickHouse) return CLICKHOUSE_FROM_WORDS;
  if (head === "for") return new Set(["update", "share", "no", "key", "of", "nowait", "skip", "locked"]);
  if (head === "window") return new Set(["as"]);
  return undefined;
}

function renderClauseBodyInline(clause: Clause, context: LayoutContext, column: number, compactOnly: boolean): string {
  const extraKeywords = clauseExtraKeywords(clause, context);
  return renderExpression(clause.body, context, column + 1, { extraKeywords, compactOnly });
}

/** Pulls a line comment that sat on the same line right after a comma back onto the previous item. */
function attachTrailingComments(items: LayoutToken[][]): Array<{ tokens: LayoutToken[]; trailingComments: LayoutToken[] }> {
  const result = items.map((tokens) => ({ tokens: [...tokens], trailingComments: [] as LayoutToken[] }));
  for (let itemIndex = 1; itemIndex < result.length; itemIndex += 1) {
    const current = result[itemIndex];
    while (current.tokens.length > 0 && current.tokens[0].kind === "lineComment" && !current.tokens[0].newlineBefore) {
      result[itemIndex - 1].trailingComments.push(current.tokens.shift()!);
    }
  }
  return result;
}

function containsLambda(tokens: Tokens): boolean {
  return tokens.some((token) => token.kind === "operator" && token.text === "->");
}

function lastDepthZeroAs(tokens: Tokens): number {
  const indexes = depthZeroIndexes(tokens);
  let found = -1;
  let caseNesting = 0;
  for (const tokenIndex of indexes) {
    if (isWord(tokens[tokenIndex], "case")) caseNesting += 1;
    if (isWord(tokens[tokenIndex], "end") && caseNesting > 0) caseNesting -= 1;
    if (isWord(tokens[tokenIndex], "as") && caseNesting === 0) found = tokenIndex;
  }
  return found;
}

function renderSelectClause(clause: Clause, context: LayoutContext, column: number): string[] {
  const headText = casedText(clause.headTokens[0], context);
  let bodyTokens: Tokens = clause.body;
  let modifierText = "";
  if (isWord(bodyTokens[0], "distinct") || isWord(bodyTokens[0], "all")) {
    let modifierLength = 1;
    if (isWord(bodyTokens[0], "distinct") && isWord(bodyTokens[1], "on") && bodyTokens[2]?.text === "(") {
      modifierLength = matchingClose(bodyTokens, 2) + 1;
    }
    modifierText = `${renderExpression(bodyTokens.slice(0, modifierLength), context, column + SELECT_ITEM_COLUMN, { extraKeywords: new Set(["on"]) })} `;
    bodyTokens = bodyTokens.slice(modifierLength);
  }
  if (bodyTokens.length === 0) return [`${headText} ${modifierText}`.trimEnd()];
  const itemColumn = column + SELECT_ITEM_COLUMN;
  const items = attachTrailingComments(splitOnCommas(bodyTokens));
  const rendered = items.map((item) => {
    const asIndex = lastDepthZeroAs(item.tokens);
    const hasAlias = asIndex > 0 && asIndex === item.tokens.length - 2;
    const expressionTokens = hasAlias ? item.tokens.slice(0, asIndex) : item.tokens;
    const expressionText = renderExpression(expressionTokens, context, itemColumn + modifierText.length);
    return {
      expressionText,
      aliasText: hasAlias ? `${casedText(item.tokens[asIndex], context)} ${item.tokens[asIndex + 1].text}` : "",
      trailingComments: item.trailingComments,
      lambda: containsLambda(item.tokens),
    };
  });
  // DataGrip keeps a list that the user already broke across lines (a newline right after a comma) one item per line.
  const alreadyBroken = items.slice(1).some((item) => item.tokens.length > 0 && item.tokens[0].newlineBefore);
  const hasComment = alreadyBroken || rendered.some((item) => item.trailingComments.length > 0 || item.expressionText.includes("--"));
  const hasMultiLineItem = rendered.some((item) => item.expressionText.includes("\n"));
  const inlineText = rendered.map((item) => (item.aliasText ? `${item.expressionText} ${item.aliasText}` : item.expressionText)).join(", ");
  const singleItem = rendered.length === 1;
  const wraps = !singleItem && (hasComment || hasMultiLineItem || rendered.some((item) => item.lambda && context.isClickHouse)
    || column + SELECT_ITEM_COLUMN + modifierText.length + inlineText.length > MAX_LINE_WIDTH);
  if (!wraps) return [`${headText} ${modifierText}${inlineText}`];
  const aliasedLengths = rendered.filter((item) => item.aliasText && !item.expressionText.includes("\n")).map((item) => item.expressionText.length);
  const alignWidth = aliasedLengths.length > 0 ? Math.max(...aliasedLengths) : 0;
  const lines: string[] = [];
  rendered.forEach((item, itemIndex) => {
    let text = item.expressionText;
    if (item.aliasText) {
      const padding = item.expressionText.includes("\n") ? 0 : alignWidth - item.expressionText.length;
      text += `${spaces(padding)} ${item.aliasText}`;
    }
    if (itemIndex < rendered.length - 1) text += ",";
    if (item.trailingComments.length > 0) text += ` ${item.trailingComments.map((comment) => comment.text).join(" ")}`;
    lines.push(itemIndex === 0 ? `${headText} ${modifierText}${text}` : `${spaces(itemColumn)}${text}`);
  });
  return lines;
}

/** Index of the first token of the join head that ends at the JOIN word at `joinIndex`. */
function joinHeadStart(tokens: Tokens, joinIndex: number): number {
  let start = joinIndex;
  while (start > 0 && tokens[start - 1].kind === "word" && JOIN_HEAD_WORDS.has(tokens[start - 1].lower)) start -= 1;
  return start;
}

function renderFromClause(clause: Clause, context: LayoutContext, column: number): string[] {
  const headText = casedText(clause.headTokens[0], context);
  const extraKeywords = context.isClickHouse ? CLICKHOUSE_FROM_WORDS : undefined;
  const joinStarts: number[] = [];
  for (const tokenIndex of depthZeroIndexes(clause.body)) {
    if (isWord(clause.body[tokenIndex], "join")) {
      const start = joinHeadStart(clause.body, tokenIndex);
      if (!joinStarts.includes(start)) joinStarts.push(start);
    }
  }
  const sourceTokens = clause.body.slice(0, joinStarts.length > 0 ? joinStarts[0] : clause.body.length);
  const lines = [`${headText} ${renderExpression(sourceTokens, context, column + headText.length + 1, { extraKeywords })}`];
  joinStarts.forEach((start, joinNumber) => {
    const end = joinNumber + 1 < joinStarts.length ? joinStarts[joinNumber + 1] : clause.body.length;
    const joinTokens = clause.body.slice(start, end);
    const joinColumn = column + JOIN_INDENT;
    lines.push(`${spaces(joinColumn)}${renderExpression(joinTokens, context, joinColumn, {
      extraKeywords: new Set(["join", "inner", "left", "right", "full", "cross", "natural", "outer", "array", "on", "using", ...(extraKeywords ?? [])]),
    })}`);
  });
  return lines;
}

/** Splits a condition list on OR if there is one at depth 0, otherwise on AND (BETWEEN … AND … is not a split). */
function splitConditions(tokens: Tokens): { separators: LayoutToken[]; parts: LayoutToken[][] } {
  const indexes = depthZeroIndexes(tokens);
  const hasOr = indexes.some((tokenIndex) => isWord(tokens[tokenIndex], "or"));
  const splitWord = hasOr ? "or" : "and";
  const parts: LayoutToken[][] = [[]];
  const separators: LayoutToken[] = [];
  const depthZero = new Set(indexes);
  let betweenPending = 0;
  let caseNesting = 0;
  tokens.forEach((token, tokenIndex) => {
    if (depthZero.has(tokenIndex)) {
      if (isWord(token, "case")) caseNesting += 1;
      if (isWord(token, "end") && caseNesting > 0) caseNesting -= 1;
      if (isWord(token, "between")) betweenPending += 1;
      if (isWord(token, splitWord) && caseNesting === 0) {
        if (splitWord === "and" && betweenPending > 0) betweenPending -= 1;
        else {
          separators.push(token);
          parts.push([]);
          return;
        }
      }
    }
    parts[parts.length - 1].push(token);
  });
  return { separators, parts };
}

function renderConditionClause(clause: Clause, context: LayoutContext, column: number): string[] {
  const headText = casedText(clause.headTokens[0], context);
  const conditionColumn = column + headText.length + 1;
  const { separators, parts } = splitConditions(clause.body);
  const lines = [`${headText} ${renderExpression(parts[0], context, conditionColumn)}`];
  parts.slice(1).forEach((part, partIndex) => {
    const separatorText = casedText(separators[partIndex], context);
    const indent = column + headText.length - separatorText.length;
    lines.push(`${spaces(indent)}${separatorText} ${renderExpression(part, context, conditionColumn)}`);
  });
  return lines;
}

function renderAssignments(items: LayoutToken[][], context: LayoutContext, itemColumn: number): string[] {
  const rendered = items.map((itemTokens) => {
    const equalsIndex = depthZeroIndexes(itemTokens).find((tokenIndex) => itemTokens[tokenIndex].text === "=");
    if (equalsIndex === undefined) return { target: "", value: renderExpression(itemTokens, context, itemColumn) };
    return {
      target: renderExpression(itemTokens.slice(0, equalsIndex), context, itemColumn),
      value: renderExpression(itemTokens.slice(equalsIndex + 1), context, itemColumn),
    };
  });
  const width = Math.max(...rendered.map((item) => item.target.length));
  return rendered.map((item, itemIndex) => {
    const text = item.target ? `${item.target}${spaces(width - item.target.length)} = ${item.value}` : item.value;
    return text + (itemIndex < rendered.length - 1 ? "," : "");
  });
}

function renderSetClause(clause: Clause, context: LayoutContext, column: number): string[] {
  const headText = casedText(clause.headTokens[0], context);
  const items = splitOnCommas(clause.body);
  const itemColumn = column + headText.length + 1;
  const assignmentLines = renderAssignments(items, context, itemColumn);
  return assignmentLines.map((line, lineIndex) => (lineIndex === 0 ? `${headText} ${line}` : `${spaces(itemColumn)}${line}`));
}

function renderOnConflictClause(clause: Clause, context: LayoutContext, column: number): string[] {
  const headText = joinCased(clause.headTokens, context);
  const setIndex = clause.body.findIndex((token, tokenIndex) => isWord(token, "set") && isWord(clause.body[tokenIndex - 1], "update"));
  const keywordWords = new Set(["do", "nothing", "update", "set", "constraint", "where"]);
  if (setIndex < 0) return [`${headText} ${renderExpression(clause.body, context, column + headText.length + 1, { extraKeywords: keywordWords })}`];
  const prefixText = `${headText} ${renderExpression(clause.body.slice(0, setIndex + 1), context, column + headText.length + 1, { extraKeywords: keywordWords })}`;
  const itemColumn = column + prefixText.length + 1;
  const assignmentLines = renderAssignments(splitOnCommas(clause.body.slice(setIndex + 1)), context, itemColumn);
  return assignmentLines.map((line, lineIndex) => (lineIndex === 0 ? `${prefixText} ${line}` : `${spaces(itemColumn)}${line}`));
}

function renderValuesRows(tokens: Tokens, context: LayoutContext, column: number, headText: string): string[] {
  const rows = splitOnCommas(tokens).map((rowTokens) => renderExpression(rowTokens, context, column + headText.length + 1));
  return rows.map((row, rowIndex) => {
    const suffix = rowIndex < rows.length - 1 ? "," : "";
    return rowIndex === 0 ? `${headText} ${row}${suffix}` : `${spaces(column + headText.length + 1)}${row}${suffix}`;
  });
}

function formatQueryLines(tokens: Tokens, context: LayoutContext, column: number, kind: QueryKind): string[] {
  const clauses = splitClauses(tokens, kind, context.isClickHouse);
  const lines: string[] = [];
  // Lines after the first of a clause already carry their absolute indentation.
  const emit = (clauseLines: string[]): void => {
    clauseLines.forEach((line, lineIndex) => lines.push(lineIndex === 0 && lines.length > 0 ? `${spaces(column)}${line}` : line));
  };
  for (const clause of clauses) {
    const head = clause.headWords.join(" ");
    if (clause.headWords.length === 0) {
      emit([renderExpression(clause.body, context, column)]);
    } else if (head === "with") {
      emit(renderWithClause(clause, context, column));
    } else if (head === "select") {
      emit(renderSelectClause(clause, context, column));
    } else if (head === "from") {
      emit(renderFromClause(clause, context, column));
    } else if (head === "where" || head === "having") {
      emit(renderConditionClause(clause, context, column));
    } else if (head === "set") {
      emit(renderSetClause(clause, context, column));
    } else if (head === "on conflict") {
      emit(renderOnConflictClause(clause, context, column));
    } else if (head === "values") {
      emit(renderValuesRows(clause.body, context, column, casedText(clause.headTokens[0], context)));
    } else if (head === "delete") {
      emit([casedText(clause.headTokens[0], context)]);
    } else if (["union", "except", "intersect"].includes(clause.headWords[0])) {
      emit([joinCased(clause.headTokens, context)]);
    } else {
      const headText = joinCased(clause.headTokens, context);
      const bodyText = renderClauseBodyInline(clause, context, column + headText.length, false);
      emit([bodyText ? `${headText} ${bodyText}` : headText]);
    }
  }
  return lines;
}

function renderWithClause(clause: Clause, context: LayoutContext, column: number): string[] {
  const headText = joinCased(clause.headTokens, context);
  let bodyTokens: Tokens = clause.body;
  let recursiveText = "";
  if (isWord(bodyTokens[0], "recursive")) {
    recursiveText = `${casedText(bodyTokens[0], context)} `;
    bodyTokens = bodyTokens.slice(1);
  }
  const items = splitOnCommas(bodyTokens);
  const itemColumn = column + headText.length + 1;
  /** Index of the `AS` of `name [(columns)] AS (SELECT …)`, or -1. */
  const cteAsIndex = (itemTokens: Tokens): number => depthZeroIndexes(itemTokens).find((tokenIndex) => tokenIndex > 0
    && isWord(itemTokens[tokenIndex], "as") && itemTokens[tokenIndex + 1]?.text === "(" && startsSubquery(itemTokens, tokenIndex + 1)) ?? -1;
  if (!items.some((itemTokens) => cteAsIndex(itemTokens) > 0)) {
    // ClickHouse `WITH <expr> AS <name>, …` (scalar aliases) stays on one line, like DataGrip.
    return [`${headText} ${recursiveText}${renderExpression(bodyTokens, context, itemColumn)}`];
  }
  const lines: string[] = [];
  items.forEach((itemTokens, itemIndex) => {
    const startColumn = itemColumn + (itemIndex === 0 ? recursiveText.length : 0);
    const asIndex = cteAsIndex(itemTokens);
    const parenIndex = asIndex + 1;
    let text: string;
    if (asIndex > 0) {
      const nameText = renderExpression(itemTokens.slice(0, asIndex), context, startColumn);
      const closeIndex = matchingClose(itemTokens, parenIndex);
      const prefix = `${nameText} ${casedText(itemTokens[asIndex], context)} (`;
      const body = renderSubquery(itemTokens.slice(parenIndex + 1, closeIndex), context, startColumn + prefix.length, false);
      text = `${prefix}${body})${itemTokens.length > closeIndex + 1 ? ` ${renderExpression(itemTokens.slice(closeIndex + 1), context, 0)}` : ""}`;
    } else {
      text = renderExpression(itemTokens, context, startColumn);
    }
    const suffix = itemIndex < items.length - 1 ? "," : "";
    if (itemIndex === 0) lines.push(`${headText} ${recursiveText}${text}${suffix}`);
    else lines.push(`${spaces(itemColumn)}${text}${suffix}`);
  });
  return lines;
}

// ---------------------------------------------------------------------------------------------------------------------
// DDL
// ---------------------------------------------------------------------------------------------------------------------

function markReferencesParens(tokens: Tokens): void {
  tokens.forEach((token, tokenIndex) => {
    if (!isWord(token, "references")) return;
    for (let scanIndex = tokenIndex + 1; scanIndex < tokens.length; scanIndex += 1) {
      const scanned = tokens[scanIndex];
      if (scanned.kind === "symbol" && scanned.text === "(") {
        scanned.forceSpaceBeforeParen = true;
        return;
      }
      if (!(scanned.kind === "word" || scanned.kind === "quotedIdentifier" || scanned.text === ".")) return;
    }
  });
}

function splitTypeAndConstraints(tokens: Tokens): { typeTokens: LayoutToken[]; constraintTokens: LayoutToken[] } {
  const indexes = depthZeroIndexes(tokens);
  const startIndex = indexes.find((tokenIndex) => tokens[tokenIndex].kind === "word" && CONSTRAINT_START_WORDS.has(tokens[tokenIndex].lower));
  const boundary = startIndex ?? tokens.length;
  return { typeTokens: tokens.slice(0, boundary), constraintTokens: tokens.slice(boundary) };
}

interface ColumnCells {
  unique: string;
  nullability: string;
  defaultText: string;
  rest: string;
}

function parseConstraintCells(constraintTokens: Tokens, context: LayoutContext): ColumnCells {
  const cells: ColumnCells = { unique: "", nullability: "", defaultText: "", rest: "" };
  const render = (tokens: Tokens): string => renderExpression(tokens, context, 0, { extraKeywords: DDL_KEYWORDS });
  let position = 0;
  if (isWord(constraintTokens[0], "unique") && constraintTokens[1]?.text !== "(") {
    cells.unique = casedText(constraintTokens[0], context);
    position = 1;
  } else if (isWord(constraintTokens[0], "primary") && isWord(constraintTokens[1], "key")) {
    // DataGrip counts a leading PRIMARY KEY / UNIQUE as part of the type cell.
    cells.unique = `${casedText(constraintTokens[0], context)} ${casedText(constraintTokens[1], context)}`;
    position = 2;
  }
  if (isWord(constraintTokens[position], "not") && isWord(constraintTokens[position + 1], "null")) {
    cells.nullability = render(constraintTokens.slice(position, position + 2));
    position += 2;
  } else if (isWord(constraintTokens[position], "null")) {
    cells.nullability = render(constraintTokens.slice(position, position + 1));
    position += 1;
  }
  if (isWord(constraintTokens[position], "default")) {
    let end = position + 1;
    const stop = new Set(["not", "primary", "unique", "references", "check", "constraint", "collate", "generated", "null"]);
    let depth = 0;
    while (end < constraintTokens.length) {
      const scanned = constraintTokens[end];
      if (isOpen(scanned)) depth += 1;
      if (isClose(scanned)) depth -= 1;
      if (depth === 0 && scanned.kind === "word" && stop.has(scanned.lower) && end > position + 1) break;
      end += 1;
    }
    cells.defaultText = render(constraintTokens.slice(position, end));
    position = end;
  }
  if (position < constraintTokens.length) cells.rest = render(constraintTokens.slice(position));
  return cells;
}

interface TableEntry {
  tableLevel: boolean;
  name: string;
  typeText: string;
  cells: ColumnCells;
  fullText: string;
}

function parseTableEntry(entryTokens: Tokens, context: LayoutContext): TableEntry {
  markReferencesParens(entryTokens);
  const first = entryTokens[0];
  const next = entryTokens[1];
  const alwaysTableLevel = ["constraint", "primary", "foreign", "projection", "exclude"].includes(first.lower);
  const weakTableLevel = (first.lower === "unique" || first.lower === "check") && next?.text === "(";
  const indexEntry = first.lower === "index" && (next?.text === "(" || depthZeroIndexes(entryTokens).some((tokenIndex) => isWord(entryTokens[tokenIndex], "type")));
  if (first.kind === "word" && TABLE_LEVEL_ENTRY_WORDS.has(first.lower) && (alwaysTableLevel || weakTableLevel || indexEntry)) {
    return {
      tableLevel: true, name: "", typeText: "", cells: { unique: "", nullability: "", defaultText: "", rest: "" },
      fullText: renderExpression(entryTokens, context, 0, { extraKeywords: new Set([...DDL_KEYWORDS, "key", "type", "granularity", "foreign", "index"]) }),
    };
  }
  const { typeTokens, constraintTokens } = splitTypeAndConstraints(entryTokens.slice(1));
  return {
    tableLevel: false,
    name: first.text,
    typeText: renderExpression(typeTokens, context, 0),
    cells: parseConstraintCells(constraintTokens, context),
    fullText: "",
  };
}

function renderColumnEntries(entries: TableEntry[], context: LayoutContext): string[] {
  const columns = entries.filter((entry) => !entry.tableLevel);
  const nameWidth = columns.length > 0 ? Math.max(...columns.map((entry) => entry.name.length)) : 0;
  const cellOne = (entry: TableEntry): string => (entry.cells.unique ? `${entry.typeText} ${entry.cells.unique}` : entry.typeText);
  const isPrimaryKeyRow = (entry: TableEntry): boolean => /^primary key$/i.test(entry.cells.unique);
  const aligned = columns.filter((entry) => entry.cells.nullability || entry.cells.defaultText);
  // A leading PRIMARY KEY overflows the type cell instead of widening it (DataGrip), UNIQUE widens it.
  const typeWidth = aligned.length > 0
    ? Math.max(...aligned.map((entry) => (isPrimaryKeyRow(entry) ? entry.typeText.length : cellOne(entry).length))) : 0;
  const nullWidth = aligned.length > 0 ? Math.max(...aligned.map((entry) => entry.cells.nullability.length)) : 0;
  return entries.map((entry) => {
    if (entry.tableLevel) return entry.fullText;
    const namePart = `${entry.name}${spaces(nameWidth - entry.name.length)}`;
    const { nullability, defaultText, rest } = entry.cells;
    if (context.isClickHouse) {
      const tail = [entry.typeText, ...[entry.cells.unique, nullability, defaultText, rest].filter(Boolean)].join(" ");
      return `${namePart} ${tail}`;
    }
    let text = namePart;
    if (!nullability && !defaultText) {
      text += ` ${[cellOne(entry), rest].filter(Boolean).join(" ")}`;
    } else if (isPrimaryKeyRow(entry)) {
      const typeAndKey = cellOne(entry);
      const defaultColumn = typeWidth + 1 + (nullWidth > 0 ? nullWidth + 1 : 0);
      text += ` ${typeAndKey}`;
      if (defaultText) text += `${spaces(Math.max(1, defaultColumn - typeAndKey.length))}${defaultText}`;
      if (nullability) text += ` ${nullability}`;
      if (rest) text += ` ${rest}`;
    } else {
      text += ` ${cellOne(entry)}${spaces(typeWidth - cellOne(entry).length)}`;
      if (defaultText) text += nullWidth > 0 ? ` ${nullability}${spaces(nullWidth - nullability.length)} ${defaultText}` : ` ${defaultText}`;
      else text += ` ${nullability}`;
      if (rest) text += ` ${rest}`;
    }
    return text.trimEnd();
  });
}

function formatCreateTable(tokens: Tokens, context: LayoutContext): string[] | null {
  const openIndex = depthZeroIndexes(tokens).find((tokenIndex) => tokens[tokenIndex].text === "(" && tokens[tokenIndex].kind === "symbol");
  if (openIndex === undefined) return null;
  const closeIndex = matchingClose(tokens, openIndex);
  if (closeIndex < 0) return null;
  const headerTokens = tokens.slice(0, openIndex);
  if (headerTokens.some((token) => isWord(token, "as") || isWord(token, "partition"))) return null;
  const headerText = renderExpression(headerTokens, context, 0, { extraKeywords: DDL_KEYWORDS });
  const entries = splitOnCommas(tokens.slice(openIndex + 1, closeIndex)).map((entryTokens) => parseTableEntry(entryTokens, context));
  const entryLines = renderColumnEntries(entries, context);
  const tailTokens = tokens.slice(closeIndex + 1);
  const lines = [headerText, "("];
  entryLines.forEach((entryLine, entryIndex) => {
    lines.push(`${context.indentUnit}${entryLine}${entryIndex < entryLines.length - 1 ? "," : ""}`);
  });
  const tailText = tailTokens.length > 0
    ? renderExpression(tailTokens, context, 0, { extraKeywords: new Set([...DDL_KEYWORDS, "key", "by"]) })
    : "";
  if (!tailText) lines.push(")");
  else if (`) ${tailText};`.length <= MAX_LINE_WIDTH) lines.push(`) ${tailText}`);
  else {
    lines.push(")");
    lines.push(`${context.indentUnit}${tailText}`);
  }
  return lines;
}

function formatCreateIndex(tokens: Tokens, context: LayoutContext): string[] {
  const parenIndex = depthZeroIndexes(tokens).find((tokenIndex) => tokens[tokenIndex].text === "(" && tokens[tokenIndex].kind === "symbol");
  if (parenIndex !== undefined) tokens[parenIndex].forceSpaceBeforeParen = true;
  return [renderExpression(tokens, context, 0, { extraKeywords: new Set([...DDL_KEYWORDS, "include", "nulls"]) })];
}

function formatCreateView(tokens: Tokens, context: LayoutContext): string[] | null {
  const indexes = depthZeroIndexes(tokens);
  const asIndex = indexes.find((tokenIndex) => isWord(tokens[tokenIndex], "as")
    && (isWord(tokens[tokenIndex + 1], "select") || isWord(tokens[tokenIndex + 1], "with")));
  if (asIndex === undefined) return null;
  const headerText = renderExpression(tokens.slice(0, asIndex + 1), context, 0, { extraKeywords: new Set([...DDL_KEYWORDS, "as"]) });
  return [headerText, ...formatQueryLines(tokens.slice(asIndex + 1), context, 0, "query")];
}

function formatCreateFunction(tokens: Tokens, context: LayoutContext): string[] | null {
  const bodyIndex = tokens.findIndex((token) => token.kind === "dollarQuoted");
  if (bodyIndex < 0) return null;
  const headerText = renderExpression(tokens.slice(0, bodyIndex), context, 0, { extraKeywords: DDL_KEYWORDS });
  const trailing = tokens.slice(bodyIndex + 1);
  const trailingText = trailing.length > 0 ? ` ${renderExpression(trailing, context, 0, { extraKeywords: DDL_KEYWORDS })}` : "";
  return [headerText, `${tokens[bodyIndex].text}${trailingText}`];
}

function formatCreate(tokens: Tokens, context: LayoutContext): string[] | null {
  const kindWord = tokens.slice(1, 8).find((token) => token.kind === "word"
    && ["table", "view", "index", "function"].includes(token.lower));
  if (!kindWord) return null;
  switch (kindWord.lower) {
    case "table": return formatCreateTable(tokens, context);
    case "view": return formatCreateView(tokens, context);
    case "index": return formatCreateIndex(tokens, context);
    case "function": return formatCreateFunction(tokens, context);
    default: return null;
  }
}

interface AlterAction {
  tokens: LayoutToken[];
  prefix: string;
  rest: string;
  aligned: boolean;
}

function parseAlterAction(actionTokens: Tokens, context: LayoutContext): AlterAction {
  const verb = actionTokens[0];
  const isColumnAction = verb !== undefined && (isWord(verb, "add") || isWord(verb, "modify")) && isWord(actionTokens[1], "column");
  if (!isColumnAction) {
    const mutation = isWord(verb, "update") || isWord(verb, "delete");
    const text = mutation ? renderMutationAction(actionTokens, context) : renderExpression(actionTokens, context, 0, { extraKeywords: DDL_KEYWORDS });
    return { tokens: [...actionTokens], prefix: text, rest: "", aligned: false };
  }
  let nameIndex = 2;
  if (isWord(actionTokens[nameIndex], "if")) nameIndex += isWord(actionTokens[nameIndex + 1], "not") ? 3 : 2;
  const prefixTokens = actionTokens.slice(0, nameIndex);
  const { typeTokens, constraintTokens } = splitTypeAndConstraints(actionTokens.slice(nameIndex + 1));
  const prefixText = `${renderExpression(prefixTokens, context, 0, { extraKeywords: DDL_KEYWORDS })} ${actionTokens[nameIndex].text}`;
  markReferencesParens(constraintTokens);
  const restParts = [
    typeTokens.length > 0 ? renderExpression(typeTokens, context, 0) : "",
    constraintTokens.length > 0 ? renderExpression(constraintTokens, context, 0, { extraKeywords: DDL_KEYWORDS }) : "",
  ].filter(Boolean);
  return { tokens: [...actionTokens], prefix: prefixText, rest: restParts.join(" "), aligned: true };
}

function renderMutationAction(actionTokens: Tokens, context: LayoutContext): string {
  const whereIndex = depthZeroIndexes(actionTokens).find((tokenIndex) => isWord(actionTokens[tokenIndex], "where") || isWord(actionTokens[tokenIndex], "in"));
  const extraKeywords = new Set(["where", "in", "partition", "update", "delete"]);
  if (whereIndex === undefined) return renderExpression(actionTokens, context, 0, { extraKeywords });
  const head = renderExpression(actionTokens.slice(0, whereIndex), context, 0, { extraKeywords });
  const tail = renderExpression(actionTokens.slice(whereIndex), context, 0, { extraKeywords });
  return `${head}\n${context.indentUnit}${tail}`;
}

function formatAlterTable(tokens: Tokens, context: LayoutContext): string[] | null {
  if (!isWord(tokens[1], "table")) return null;
  let position = 2;
  if (isWord(tokens[position], "if") && isWord(tokens[position + 1], "exists")) position += 2;
  if (isWord(tokens[position], "only")) position += 1;
  while (position < tokens.length && (tokens[position].kind === "word" || tokens[position].kind === "quotedIdentifier")) {
    const afterName = tokens[position + 1];
    position += 1;
    if (afterName && afterName.kind === "symbol" && afterName.text === ".") {
      position += 1;
      continue;
    }
    break;
  }
  if (isWord(tokens[position], "on") && isWord(tokens[position + 1], "cluster")) position += 3;
  if (position >= tokens.length || !ALTER_ACTION_WORDS.has(tokens[position].lower)) return null;
  const headerText = renderExpression(tokens.slice(0, position), context, 0, { extraKeywords: new Set(["alter", "table", "if", "exists", "only", "cluster"]) });
  const actionTokens = tokens.slice(position);
  const mutation = isWord(actionTokens[0], "update") || isWord(actionTokens[0], "delete");
  const actions = (mutation ? [actionTokens] : splitOnCommas(actionTokens)).map((part) => parseAlterAction(part, context));
  const alignedActions = actions.filter((action) => action.aligned);
  const prefixWidth = alignedActions.length > 0 ? Math.max(...alignedActions.map((action) => action.prefix.length)) : 0;
  const lines = [headerText];
  actions.forEach((action, actionIndex) => {
    const body = action.aligned
      ? `${action.prefix}${spaces(prefixWidth - action.prefix.length)}${action.rest ? ` ${action.rest}` : ""}`
      : action.prefix;
    const indented = body.split("\n").map((part, partIndex) => (partIndex === 0 ? `${context.indentUnit}${part}` : `${context.indentUnit}${part.trimStart()}`));
    indented[indented.length - 1] += actionIndex < actions.length - 1 ? "," : "";
    lines.push(...indented);
  });
  return lines;
}

function formatInsert(tokens: Tokens, context: LayoutContext): string[] | null {
  const indexes = depthZeroIndexes(tokens);
  const bodyStart = indexes.find((tokenIndex) => tokenIndex > 1 && ["values", "select", "with"].includes(tokens[tokenIndex].lower)
    && tokens[tokenIndex].kind === "word");
  if (bodyStart === undefined) return null;
  const headerTokens = tokens.slice(0, bodyStart);
  const parenIndex = headerTokens.findIndex((token) => token.kind === "symbol" && token.text === "(");
  if (parenIndex > 0) headerTokens[parenIndex].forceSpaceBeforeParen = true;
  const headerText = renderExpression(headerTokens, context, 0, { extraKeywords: new Set(["insert", "into", "overwrite"]) });
  return [headerText, ...formatQueryLines(tokens.slice(bodyStart), context, 0, "query")];
}

function formatGeneric(tokens: Tokens, context: LayoutContext): string[] {
  // Only the leading run of keywords (and a trailing CASCADE/RESTRICT) is cased; a later name equal to one is left alone.
  let leadingKeywordCount = 0;
  while (leadingKeywordCount < tokens.length && tokens[leadingKeywordCount].kind === "word"
    && GENERIC_LEADING_KEYWORDS.has(tokens[leadingKeywordCount].lower)) leadingKeywordCount += 1;
  const lastIndex = tokens.length - 1;
  const lastWord = tokens[lastIndex]?.lower;
  const trailingKeyword = leadingKeywordCount < tokens.length
    && (lastWord === "cascade" || lastWord === "restrict" || (lastWord === "final" && isWord(tokens[0], "optimize")));
  const setToIndex = isWord(tokens[0], "set") ? tokens.findIndex((token, tokenIndex) => tokenIndex > 1 && isWord(token, "to")) : -1;
  const parenAfterKeywords = leadingKeywordCount > 0 ? leadingKeywordCount : -1;
  const forced = tokens.map((token, tokenIndex) => (tokenIndex === parenAfterKeywords && token.text === "(" ? { ...token, forceSpaceBeforeParen: true } : token))
    .map((token, tokenIndex) => (tokenIndex < leadingKeywordCount || tokenIndex === setToIndex || (trailingKeyword && tokenIndex === lastIndex)
    ? { ...token, text: casedText(token, context) } : token));
  return [renderExpression(forced, context, 0, {})];
}

function formatStatementTokens(tokens: LayoutToken[], context: LayoutContext): string[] {
  const first = tokens[0];
  if (isWord(first, "select") || isWord(first, "with") || isWord(first, "values")) return formatQueryLines(tokens, context, 0, "query");
  if (isWord(first, "update")) return formatQueryLines(tokens, context, 0, "update");
  if (isWord(first, "delete")) return formatQueryLines(tokens, context, 0, "delete");
  if (isWord(first, "insert")) return formatInsert(tokens, context) ?? formatGeneric(tokens, context);
  if (isWord(first, "create")) return formatCreate(tokens, context) ?? formatDdlFallback(tokens, context);
  if (isWord(first, "alter")) return formatAlterTable(tokens, context) ?? formatDdlFallback(tokens, context);
  return formatGeneric(tokens, context);
}

function formatDdlFallback(tokens: Tokens, context: LayoutContext): string[] {
  return [renderExpression(tokens, context, 0, { extraKeywords: new Set([...DDL_KEYWORDS].filter((word) => word !== "type" && word !== "comment")) })];
}

// ---------------------------------------------------------------------------------------------------------------------
// Statements
// ---------------------------------------------------------------------------------------------------------------------

interface StatementSlice {
  tokens: LayoutToken[];
  hasSemicolon: boolean;
  blankLinesBefore: number;
}

function splitStatements(sqlText: string, dialect: FormatDialect): StatementSlice[] {
  const lexed = lexSql(sqlText, dialect).tokens;
  const layoutTokens = toLayoutTokens(sqlText, dialect);
  const slices: StatementSlice[] = [];
  let current: LayoutToken[] = [];
  let previousEnd = 0;
  let firstStart = -1;
  let blankLinesBefore = 0;
  const gapBlankLines = (gapStart: number, gapEnd: number): number => {
    const newlines = (sqlText.slice(gapStart, gapEnd).match(/\n/g) ?? []).length;
    return Math.max(0, newlines - 1);
  };
  lexed.forEach((sqlToken, tokenIndex) => {
    if (current.length === 0) {
      firstStart = sqlToken.start;
      blankLinesBefore = slices.length === 0 ? 0 : gapBlankLines(previousEnd, firstStart);
    }
    if (sqlToken.kind === "symbol" && sqlToken.value === ";") {
      slices.push({ tokens: current, hasSemicolon: true, blankLinesBefore });
      current = [];
      previousEnd = sqlToken.end;
      return;
    }
    current.push(layoutTokens[tokenIndex]);
  });
  if (current.length > 0) slices.push({ tokens: current, hasSemicolon: false, blankLinesBefore });
  return slices;
}

function layoutOneStatement(slice: StatementSlice, context: LayoutContext): string {
  const leadingComments: LayoutToken[] = [];
  let bodyStart = 0;
  while (bodyStart < slice.tokens.length && isComment(slice.tokens[bodyStart])) {
    leadingComments.push(slice.tokens[bodyStart]);
    bodyStart += 1;
  }
  const bodyTokens = slice.tokens.slice(bodyStart);
  const commentLines = leadingComments.map((comment) => comment.text);
  if (bodyTokens.length === 0) return `${commentLines.join("\n")}${slice.hasSemicolon ? ";" : ""}`;
  const lines = formatStatementTokens(bodyTokens, context);
  const lastToken = bodyTokens[bodyTokens.length - 1];
  const terminator = slice.hasSemicolon ? ";" : "";
  if (terminator) {
    if (lastToken.kind === "lineComment") lines.push(terminator);
    else lines[lines.length - 1] += terminator;
  }
  return [...commentLines, ...lines].join("\n");
}

/** DataGrip-style layout of `sqlText`. The caller verifies the result against the input token by token. */
export function layoutSql(sqlText: string, dialect: FormatDialect, settings: FormatSettings = DEFAULT_FORMAT_SETTINGS): string {
  const context: LayoutContext = {
    isClickHouse: dialect === "clickhouse",
    keywordCase: settings.keywordCase,
    indentUnit: settings.indent === "tab" ? "\t" : " ".repeat(settings.indent === "2" ? 2 : 4),
    linesBetweenStatements: settings.linesBetweenStatements,
  };
  const slices = splitStatements(sqlText, dialect);
  let result = "";
  slices.forEach((slice, sliceIndex) => {
    if (sliceIndex > 0) {
      const blankLines = Math.max(Math.min(slice.blankLinesBefore, MAX_KEPT_BLANK_LINES), context.linesBetweenStatements);
      result += "\n".repeat(blankLines + 1);
    }
    result += layoutOneStatement(slice, context);
  });
  return result;
}
