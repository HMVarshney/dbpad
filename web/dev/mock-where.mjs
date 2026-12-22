// WHERE evaluation for mock-server.mjs. The UI writes column filters as plain WHERE text (no bound parameters), so
// the mock reads that text: AND-separated terms of `<col> <op> <literal>`, `<col> IN (<literals>)`, `<col> [NOT] IN`,
// `(<col> IN (…) OR <col> IS NULL)`, `<col> IS [NOT] NULL`, `<col>::text ILIKE '<pattern>'`, `toString(<col>) [I]LIKE '<pattern>'`
// with "quoted", `quoted` or bare names, plus the legacy free-text `id > N`. Keywords are case-insensitive, literals keep their case.

/** Where a quoted token ends: ClickHouse reads backslash escapes everywhere, Postgres only inside E'…' strings. */
function quoteStartState(text, i, dialect) {
  const character = text[i];
  const isEscapeString = character === "'" && /[eE]/.test(text[i - 1] ?? "") && !/\w/.test(text[i - 2] ?? " ");
  return { quote: character, escapes: dialect === "clickhouse" || isEscapeString };
}

export function splitTopLevel(text, keyword, dialect = "postgres") {
  const parts = []; let depth = 0; let open = null; let start = 0;
  const keywordPattern = new RegExp(`^\\s${keyword}\\s`, "i");
  for (let i = 0; i < text.length; i++) {
    const character = text[i];
    if (open) {
      if (character === "\\" && open.escapes) { i++; continue; }
      if (character === open.quote) { if (text[i + 1] === open.quote) i++; else open = null; }
      continue;
    }
    if (character === "'" || character === '"' || character === "`") { open = quoteStartState(text, i, dialect); continue; }
    if (character === "(") depth++;
    if (character === ")") depth--;
    if (depth === 0) {
      const match = keywordPattern.exec(text.slice(i));
      if (match) { parts.push(text.slice(start, i)); start = i + match[0].length; i = start - 1; }
    }
  }
  parts.push(text.slice(start));
  return parts.map((part) => part.trim());
}

function stripOuterParens(text, dialect) {
  let current = text.trim();
  while (current.startsWith("(") && current.endsWith(")")) {
    let depth = 0; let closesAtEnd = true; let open = null;
    for (let i = 0; i < current.length; i++) {
      const character = current[i];
      if (open) {
        if (character === "\\" && open.escapes) i++;
        else if (character === open.quote) { if (current[i + 1] === open.quote) i++; else open = null; }
        continue;
      }
      if (character === "'" || character === '"' || character === "`") { open = quoteStartState(current, i, dialect); continue; }
      if (character === "(") depth++;
      if (character === ")") depth--;
      if (depth === 0 && i < current.length - 1) { closesAtEnd = false; break; }
    }
    if (!closesAtEnd) break;
    current = current.slice(1, -1).trim();
  }
  return current;
}

/** Reads one literal at the start of `text`: { value, rest } (NULL → null), or null when it is not a literal. */
export function readLiteral(text, dialect = "postgres") {
  const trimmed = text.trimStart();
  const stringStart = /^[eE]?'/.exec(trimmed);
  if (stringStart) {
    let value = ""; let i = stringStart[0].length;
    const escapes = dialect === "clickhouse" || stringStart[0].length === 2;
    for (; i < trimmed.length; i++) {
      const character = trimmed[i];
      if (character === "\\" && escapes) {
        const escaped = trimmed[++i];
        value += escaped === "n" ? "\n" : escaped === "r" ? "\r" : escaped === "t" ? "\t" : escaped === "0" ? "\0" : escaped;
      } else if (character === "'") {
        if (trimmed[i + 1] === "'") { value += "'"; i++; } else return { value, rest: trimmed.slice(i + 1) };
      } else value += character;
    }
    return null;
  }
  let match;
  if ((match = /^(null)\b/i.exec(trimmed))) return { value: null, rest: trimmed.slice(match[0].length) };
  if ((match = /^(true|false)\b/i.exec(trimmed))) return { value: match[1].toLowerCase() === "true", rest: trimmed.slice(match[0].length) };
  if ((match = /^-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/.exec(trimmed))) return { value: Number(match[0]), rest: trimmed.slice(match[0].length) };
  return null;
}

function readIdentifier(text) {
  let match;
  if ((match = /^"((?:[^"]|"")*)"/.exec(text))) return { name: match[1].replace(/""/g, '"'), rest: text.slice(match[0].length) };
  if ((match = /^`((?:[^`\\]|\\.)*)`/.exec(text))) return { name: match[1].replace(/\\(.)/g, "$1"), rest: text.slice(match[0].length) };
  if ((match = /^[A-Za-z_]\w*/.exec(text))) return { name: match[0], rest: text.slice(match[0].length) };
  return null;
}

function sameValue(cellValue, literalValue) {
  if (literalValue === null || cellValue === null) return false;
  if (typeof cellValue === "number") return cellValue === Number(literalValue);
  return String(cellValue) === String(literalValue);
}

function compare(cellValue, literalValue) {
  if (literalValue === null || cellValue === null) return undefined;
  const left = typeof cellValue === "number" ? cellValue : String(cellValue);
  const right = typeof cellValue === "number" ? Number(literalValue) : String(literalValue);
  return left < right ? -1 : left > right ? 1 : 0;
}

function likeToRegExp(pattern, caseInsensitive) {
  let source = "";
  for (let i = 0; i < pattern.length; i++) {
    const character = pattern[i];
    if (character === "\\") { source += (pattern[++i] ?? "\\").replace(/[.*+?^${}()|[\]\\]/g, "\\$&"); }
    else if (character === "%") source += "[\\s\\S]*";
    else if (character === "_") source += "[\\s\\S]";
    else source += character.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  }
  return new RegExp(`^${source}$`, caseInsensitive ? "i" : "");
}

export function evaluateClause(clauseText, row, columnIndexMap, dialect = "postgres") {
  const clause = stripOuterParens(clauseText, dialect);
  const alternatives = splitTopLevel(clause, "or", dialect);
  if (alternatives.length > 1) return alternatives.some((alternative) => evaluateClause(alternative, row, columnIndexMap, dialect));
  let match;
  if ((match = /^id > (\d+)$/i.exec(clause))) return row[0] > Number(match[1]);
  let rest = clause;
  let wrappedInToString = false;
  if ((match = /^toString\(\s*/i.exec(rest))) { wrappedInToString = true; rest = rest.slice(match[0].length); }
  const identifier = readIdentifier(rest);
  if (!identifier) throw new Error(`mock cannot evaluate: ${clause}`);
  const columnIndex = columnIndexMap[identifier.name.toLowerCase()] ?? columnIndexMap[identifier.name];
  if (columnIndex === undefined) throw new Error(`mock: unknown column in: ${clause}`);
  const cellValue = row[columnIndex];
  rest = identifier.rest.trim();
  if (wrappedInToString) rest = rest.replace(/^\)\s*/, "");
  rest = rest.replace(/^::\s*\w+\s*/, "");
  if (/^is\s+null$/i.test(rest)) return cellValue === null;
  if (/^is\s+not\s+null$/i.test(rest)) return cellValue !== null;
  if ((match = /^(not\s+)?(i?like)\s+/i.exec(rest))) {
    const literal = readLiteral(rest.slice(match[0].length), dialect);
    if (!literal || literal.rest.trim() !== "") throw new Error(`mock cannot evaluate: ${clause}`);
    const matches = cellValue !== null && likeToRegExp(String(literal.value), match[2].toLowerCase() === "ilike").test(String(cellValue));
    return match[1] ? !matches : matches;
  }
  if ((match = /^(not\s+)?in\s*\(/i.exec(rest))) {
    let remaining = rest.slice(match[0].length);
    const literalValues = [];
    for (;;) {
      const literal = readLiteral(remaining, dialect);
      if (!literal) throw new Error(`mock cannot evaluate: ${clause}`);
      literalValues.push(literal.value);
      remaining = literal.rest.trimStart();
      if (remaining.startsWith(",")) { remaining = remaining.slice(1); continue; }
      if (remaining.startsWith(")") && remaining.slice(1).trim() === "") break;
      throw new Error(`mock cannot evaluate: ${clause}`);
    }
    const isIn = literalValues.some((literalValue) => sameValue(cellValue, literalValue));
    return match[1] ? !isIn && cellValue !== null : isIn;
  }
  if ((match = /^(=|<>|!=|<=|>=|<|>)\s*/.exec(rest))) {
    const literal = readLiteral(rest.slice(match[0].length), dialect);
    if (!literal || literal.rest.trim() !== "") throw new Error(`mock cannot evaluate: ${clause}`);
    const ordering = compare(cellValue, literal.value);
    if (ordering === undefined) return false;
    return { "=": ordering === 0, "<>": ordering !== 0, "!=": ordering !== 0, "<": ordering < 0, ">": ordering > 0, "<=": ordering <= 0, ">=": ordering >= 0 }[match[1]];
  }
  throw new Error(`mock cannot evaluate: ${clause}`);
}

/** Whether `row` satisfies the whole WHERE text (AND of clauses). */
export function rowMatchesWhere(whereText, row, columnIndexMap, dialect = "postgres") {
  return splitTopLevel(whereText, "and", dialect).every((clause) => evaluateClause(clause, row, columnIndexMap, dialect));
}
