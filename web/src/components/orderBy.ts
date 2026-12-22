import type { Column } from "../types";
import { quoteIdentifier, type SqlDialect } from "./columnFilters";
import type { SortDirection, SortKey } from "./sqlWrap";

/** One `ORDER BY` item the header-sort understands: a plain column with an optional direction. */
interface ParsedOrderByItem {
  text: string;
  columnName?: string;
  direction: SortDirection;
}

const ORDER_BY_ITEM_PATTERN = /^(?:"((?:[^"]|"")+)"|`((?:[^`\\]|\\.)+)`|([A-Za-z_][\w$]*))\s*(asc|desc)?$/i;

/** Splits on commas that are outside quotes and parentheses. */
function splitTopLevel(orderByText: string): string[] {
  const items: string[] = [];
  let depth = 0;
  let quote = "";
  let current = "";
  for (let position = 0; position < orderByText.length; position++) {
    const character = orderByText[position];
    if (quote !== "") {
      current += character;
      if (character === "\\" && quote === "`") current += orderByText[++position] ?? "";
      else if (character === quote) quote = "";
      continue;
    }
    if (character === '"' || character === "'" || character === "`") quote = character;
    else if (character === "(") depth++;
    else if (character === ")") depth--;
    if (character === "," && depth === 0) {
      items.push(current);
      current = "";
    } else {
      current += character;
    }
  }
  items.push(current);
  return items.map((item) => item.trim()).filter((item) => item !== "");
}

function parseItem(itemText: string): ParsedOrderByItem {
  const match = ORDER_BY_ITEM_PATTERN.exec(itemText);
  if (!match) return { text: itemText, direction: "asc" };
  const columnName = match[1] !== undefined ? match[1].replace(/""/g, '"')
    : match[2] !== undefined ? match[2].replace(/\\(.)/g, "$1") : match[3];
  return { text: itemText, columnName, direction: match[4]?.toLowerCase() === "desc" ? "desc" : "asc" };
}

/**
 * The ORDER BY text after a header click: ascending → descending → removed for that column. A plain click
 * replaces the whole text, shift adds or cycles the column as an extra key (other items stay as typed).
 */
export function nextOrderByText(
  currentText: string, columnName: string, additive: boolean, dialect: SqlDialect,
): string {
  const items = splitTopLevel(currentText).map(parseItem);
  const existingIndex = items.findIndex((item) => item.columnName === columnName);
  const existing = existingIndex >= 0 ? items[existingIndex] : undefined;
  const newDirection: SortDirection | undefined = existing === undefined ? "asc" : existing.direction === "asc" ? "desc" : undefined;
  const newItemText = newDirection ? `${quoteIdentifier(columnName, dialect)} ${newDirection.toUpperCase()}` : undefined;
  if (!additive) return newItemText ?? "";
  const nextItems = items.map((item) => item.text);
  if (existingIndex < 0) nextItems.push(newItemText as string);
  else if (newItemText === undefined) nextItems.splice(existingIndex, 1);
  else nextItems[existingIndex] = newItemText;
  return nextItems.join(", ");
}

/** The grid's sort arrows for a table tab, read back from its ORDER BY text (items it cannot read are skipped). */
export function sortKeysFromOrderBy(orderByText: string, columns: readonly Column[]): SortKey[] {
  const sortKeys: SortKey[] = [];
  for (const item of splitTopLevel(orderByText).map(parseItem)) {
    if (item.columnName === undefined) continue;
    const columnIndex = columns.findIndex((column) => column.name === item.columnName);
    if (columnIndex >= 0 && !sortKeys.some((sortKey) => sortKey.columnIndex === columnIndex)) {
      sortKeys.push({ columnIndex, direction: item.direction });
    }
  }
  return sortKeys;
}
