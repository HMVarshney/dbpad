/**
 * A small Markdown parser for answers of the model. Pure, linear in the input, never throws.
 * The text is untrusted (database rows can carry planted text): there is no HTML, no image and no link node,
 * so nothing in it can be loaded or clicked.
 */

export type Inline =
  | { kind: "text"; text: string }
  | { kind: "code"; text: string }
  | { kind: "bold"; children: Inline[] }
  | { kind: "italic"; children: Inline[] };

export interface ListItem {
  content: Inline[];
  sublist?: ListBlock;
}

export interface ListBlock {
  kind: "list";
  ordered: boolean;
  /** First number of an ordered list. */
  start: number;
  items: ListItem[];
}

export type Block =
  | { kind: "paragraph"; content: Inline[] }
  | { kind: "heading"; level: number; content: Inline[] }
  /** `closed` is false while the closing fence has not streamed in yet. */
  | { kind: "code"; language: string; text: string; closed: boolean }
  | { kind: "rule" }
  | { kind: "table"; header: Inline[][]; rows: Inline[][][] }
  | ListBlock;

const MAX_NESTING = 6;
const MAX_LINK_LABEL = 1000;
const MAX_LINK_ADDRESS = 4000;
const MAX_TABLE_COLUMNS = 64;

const LETTER_OR_DIGIT = /[\p{L}\p{N}]/u;
const ESCAPABLE = "\\`*_{}[]()#+-.!|<>~";

function isWordCharacter(character: string | undefined): boolean {
  return character !== undefined && LETTER_OR_DIGIT.test(character);
}

function isSpace(character: string | undefined): boolean {
  return character === undefined || character === " " || character === "\n" || character === "\t";
}

/**
 * Finds the next position at or after `from`. The answer is remembered and `from` only grows, so a text full of
 * openers without closers is still scanned once.
 */
function rememberingFinder(find: (from: number) => number): (from: number) => number {
  let lastFound: number | undefined;
  return (from) => {
    if (lastFound === undefined || (lastFound !== -1 && lastFound < from)) lastFound = find(from);
    return lastFound;
  };
}

function canCloseEmphasis(source: string, position: number, delimiter: string): boolean {
  if (isSpace(source[position - 1])) return false;
  const following = source[position + delimiter.length];
  if (delimiter[0] === "_") return !isWordCharacter(following);
  // `(*)` is SQL, not emphasis
  return !(delimiter === "*" && source[position - 1] === "(" && following === ")");
}

function canOpenEmphasis(source: string, position: number, delimiter: string): boolean {
  const following = source[position + delimiter.length];
  if (isSpace(following) || following === delimiter[0]) return delimiter.length === 2 && following === delimiter[0];
  const previous = source[position - 1];
  if (delimiter[0] === "_") return !isWordCharacter(previous);
  if (delimiter === "*") {
    if (previous === "(" && following === ")") return false;
    return !(isWordCharacter(previous) && isWordCharacter(following));
  }
  return true;
}

function emphasisFinder(source: string, delimiter: string): (from: number) => number {
  return rememberingFinder((from) => {
    let position = source.indexOf(delimiter, from);
    while (position !== -1) {
      // in `***both***` the bold closes on the last two stars
      if (delimiter.length === 2 && source[position + 2] === delimiter[0]) position += 1;
      else if (canCloseEmphasis(source, position, delimiter)) return position;
      else position += delimiter.length;
      position = source.indexOf(delimiter, position);
    }
    return -1;
  });
}

/** Start positions of the backtick runs, by run length. */
function backtickRuns(source: string): Map<number, number[]> {
  const runsByLength = new Map<number, number[]>();
  let position = source.indexOf("`");
  while (position !== -1) {
    let end = position;
    while (source[end] === "`") end += 1;
    const runs = runsByLength.get(end - position);
    if (runs) runs.push(position);
    else runsByLength.set(end - position, [position]);
    position = source.indexOf("`", end);
  }
  return runsByLength;
}

export function parseInline(source: string, depth = 0): Inline[] {
  if (depth >= MAX_NESTING) return source ? [{ kind: "text", text: source }] : [];
  const nodes: Inline[] = [];
  let pendingText = "";
  const pushNode = (node: Inline) => {
    if (pendingText) nodes.push({ kind: "text", text: pendingText });
    pendingText = "";
    nodes.push(node);
  };

  const runsByLength = backtickRuns(source);
  const runPointers = new Map<number, number>();
  const closingBacktickRun = (length: number, from: number): number => {
    const runs = runsByLength.get(length);
    if (!runs) return -1;
    let pointer = runPointers.get(length) ?? 0;
    while (pointer < runs.length && runs[pointer] < from) pointer += 1;
    runPointers.set(length, pointer);
    return pointer < runs.length ? runs[pointer] : -1;
  };
  const emphasisClosers = new Map(["**", "__", "*", "_"].map((delimiter) => [delimiter, emphasisFinder(source, delimiter)]));
  const labelEnd = rememberingFinder((from) => source.indexOf("](", from));
  const addressEnd = rememberingFinder((from) => source.indexOf(")", from));

  let position = 0;
  while (position < source.length) {
    const character = source[position];
    if (character === "\\" && position + 1 < source.length && ESCAPABLE.includes(source[position + 1])) {
      pendingText += source[position + 1];
      position += 2;
      continue;
    }
    if (character === "`") {
      let end = position;
      while (source[end] === "`") end += 1;
      const closer = closingBacktickRun(end - position, end);
      if (closer === -1) {
        pendingText += source.slice(position, end);
        position = end;
        continue;
      }
      let code = source.slice(end, closer);
      if (code.length > 2 && code.startsWith(" ") && code.endsWith(" ")) code = code.slice(1, -1);
      pushNode({ kind: "code", text: code });
      position = closer + (end - position);
      continue;
    }
    // images and links stay text: an image as written, a link as its label and address
    const isImage = character === "!" && source[position + 1] === "[";
    if (isImage || character === "[") {
      const labelStart = position + (isImage ? 2 : 1);
      const labelStop = labelEnd(labelStart);
      if (labelStop !== -1 && labelStop - labelStart <= MAX_LINK_LABEL) {
        const addressStop = addressEnd(labelStop + 2);
        if (addressStop !== -1 && addressStop - labelStop <= MAX_LINK_ADDRESS) {
          const label = source.slice(labelStart, labelStop);
          const address = source.slice(labelStop + 2, addressStop);
          pendingText += isImage ? source.slice(position, addressStop + 1) : label === address ? address : `${label} (${address})`;
          position = addressStop + 1;
          continue;
        }
      }
    }
    if (character === "*" || character === "_") {
      const delimiter = source[position + 1] === character ? character + character : character;
      if (canOpenEmphasis(source, position, delimiter)) {
        const closer = emphasisClosers.get(delimiter)!(position + delimiter.length + 1);
        if (closer !== -1) {
          const children = parseInline(source.slice(position + delimiter.length, closer), depth + 1);
          pushNode({ kind: delimiter.length === 2 ? "bold" : "italic", children });
          position = closer + delimiter.length;
          continue;
        }
      }
      pendingText += delimiter;
      position += delimiter.length;
      continue;
    }
    pendingText += character;
    position += 1;
  }
  if (pendingText) nodes.push({ kind: "text", text: pendingText });
  return nodes;
}

// `[\s\S]` rather than `.`: a line separator character must not make these backtrack
const FENCE_PATTERN = /^(\s*)(`{3,}|~{3,})([\s\S]*)$/;
const HEADING_PATTERN = /^ {0,3}(#{1,6})[ \t]([\s\S]*)$/;
const RULE_PATTERN = /^ {0,3}(?:(?:-[ \t]*){3,}|(?:\*[ \t]*){3,}|(?:_[ \t]*){3,})$/;
const LIST_PATTERN = /^( *)([-*+]|\d{1,9}[.)])[ \t]([\s\S]*)$/;
const DELIMITER_CELL_PATTERN = /^:?-+:?$/;

function splitTableRow(line: string): string[] {
  const trimmed = line.trim();
  const cells: string[] = [];
  let cell = "";
  for (let i = trimmed.startsWith("|") ? 1 : 0; i < trimmed.length; i++) {
    if (trimmed[i] === "\\" && trimmed[i + 1] === "|") {
      cell += "|";
      i += 1;
    } else if (trimmed[i] === "|") {
      cells.push(cell.trim());
      cell = "";
    } else {
      cell += trimmed[i];
    }
  }
  if (cell.trim() !== "" || !trimmed.endsWith("|")) cells.push(cell.trim());
  return cells;
}

function startsTable(lines: readonly string[], index: number): boolean {
  const delimiterLine = lines[index + 1];
  if (!lines[index].includes("|") || delimiterLine === undefined || !delimiterLine.includes("-")) return false;
  const delimiterCells = splitTableRow(delimiterLine);
  const headerCells = splitTableRow(lines[index]);
  return headerCells.length <= MAX_TABLE_COLUMNS && delimiterCells.length === headerCells.length
    && delimiterCells.every((cell) => DELIMITER_CELL_PATTERN.test(cell));
}

function startsBlock(lines: readonly string[], index: number): boolean {
  const line = lines[index];
  return FENCE_PATTERN.test(line) || HEADING_PATTERN.test(line) || RULE_PATTERN.test(line) || LIST_PATTERN.test(line)
    || startsTable(lines, index);
}

interface ParsedBlock {
  block: Block;
  nextIndex: number;
}

function parseFence(lines: readonly string[], index: number, fence: RegExpExecArray): ParsedBlock {
  const [, indent, marker, info] = fence;
  const codeLines: string[] = [];
  let nextIndex = index + 1;
  let closed = false;
  while (nextIndex < lines.length && !closed) {
    const line = lines[nextIndex];
    const trimmed = line.trim();
    nextIndex += 1;
    if (trimmed.length >= marker.length && trimmed === marker[0].repeat(trimmed.length)) {
      closed = true;
    } else {
      let strip = 0;
      while (strip < indent.length && line[strip] === " ") strip += 1;
      codeLines.push(line.slice(strip));
    }
  }
  const language = info.trim().split(/\s/)[0].toLowerCase();
  return { block: { kind: "code", language, text: codeLines.join("\n"), closed }, nextIndex };
}

interface ListEntry {
  indent: number;
  marker: string;
  lines: string[];
}

function listOf(entry: ListEntry): ListBlock {
  const ordered = /\d/.test(entry.marker);
  return { kind: "list", ordered, start: ordered ? Number.parseInt(entry.marker, 10) : 1, items: [] };
}

/** One level of nesting; deeper items join it. A different kind of marker at the top level ends the list. */
function parseList(lines: readonly string[], index: number): ParsedBlock {
  const entries: ListEntry[] = [];
  let nextIndex = index;
  let baseIndent = 0;
  let orderedList = false;
  while (nextIndex < lines.length) {
    const line = lines[nextIndex];
    const item = LIST_PATTERN.exec(line);
    if (item && !RULE_PATTERN.test(line)) {
      const indent = item[1].length;
      const ordered = /\d/.test(item[2]);
      if (entries.length === 0) {
        baseIndent = indent;
        orderedList = ordered;
      } else if (indent < baseIndent + 2 && ordered !== orderedList) {
        break;
      }
      entries.push({ indent, marker: item[2], lines: [item[3]] });
      nextIndex += 1;
    } else if (line.trim() === "") {
      let following = nextIndex + 1;
      while (following < lines.length && lines[following].trim() === "") following += 1;
      if (following >= lines.length || !(LIST_PATTERN.test(lines[following]) || lines[following].startsWith("  "))) break;
      nextIndex = following;
    } else if (line.startsWith("  ") && !FENCE_PATTERN.test(line)) {
      entries[entries.length - 1].lines.push(line.trim());
      nextIndex += 1;
    } else {
      break;
    }
  }
  const list = listOf(entries[0]);
  for (const entry of entries) {
    const listItem: ListItem = { content: parseInline(entry.lines.join("\n")) };
    const parentItem = list.items[list.items.length - 1];
    if (parentItem && entry.indent >= baseIndent + 2) {
      parentItem.sublist ??= listOf(entry);
      parentItem.sublist.items.push(listItem);
    } else {
      list.items.push(listItem);
    }
  }
  return { block: list, nextIndex };
}

function parseTable(lines: readonly string[], index: number): ParsedBlock {
  const header = splitTableRow(lines[index]);
  const rows: Inline[][][] = [];
  let nextIndex = index + 2;
  while (nextIndex < lines.length && lines[nextIndex].includes("|")) {
    const cells = splitTableRow(lines[nextIndex]);
    rows.push(header.map((_, columnIndex) => parseInline(cells[columnIndex] ?? "")));
    nextIndex += 1;
  }
  return { block: { kind: "table", header: header.map((cell) => parseInline(cell)), rows }, nextIndex };
}

export function parseMarkdown(source: string): Block[] {
  const lines = source.split(/\r?\n/);
  const blocks: Block[] = [];
  let index = 0;
  while (index < lines.length) {
    const line = lines[index];
    if (line.trim() === "") {
      index += 1;
      continue;
    }
    const fence = FENCE_PATTERN.exec(line);
    const heading = fence ? null : HEADING_PATTERN.exec(line);
    let parsed: ParsedBlock;
    if (fence) {
      parsed = parseFence(lines, index, fence);
    } else if (heading) {
      let title = heading[2].trim();
      let end = title.length;
      while (title[end - 1] === "#") end -= 1;
      if (end < title.length && (end === 0 || title[end - 1] === " ")) title = title.slice(0, end).trim();
      parsed = { block: { kind: "heading", level: heading[1].length, content: parseInline(title) }, nextIndex: index + 1 };
    } else if (RULE_PATTERN.test(line)) {
      parsed = { block: { kind: "rule" }, nextIndex: index + 1 };
    } else if (LIST_PATTERN.test(line)) {
      parsed = parseList(lines, index);
    } else if (startsTable(lines, index)) {
      parsed = parseTable(lines, index);
    } else {
      let nextIndex = index + 1;
      while (nextIndex < lines.length && lines[nextIndex].trim() !== "" && !startsBlock(lines, nextIndex)) nextIndex += 1;
      parsed = { block: { kind: "paragraph", content: parseInline(lines.slice(index, nextIndex).join("\n")) }, nextIndex };
    }
    blocks.push(parsed.block);
    index = parsed.nextIndex;
  }
  return blocks;
}

/** A finished SQL block: tagged sql, or untagged and starting like a query. */
export function isSqlBlock(block: { language: string; text: string; closed: boolean }): boolean {
  if (!block.closed || block.text.trim() === "") return false;
  return block.language === "sql" || (block.language === "" && /^\s*(select|with)\b/i.test(block.text));
}
