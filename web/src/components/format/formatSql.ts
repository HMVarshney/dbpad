import { compareTokenStreams, lexSql, type FormatDialect } from "./sqlTokens";
import { layoutSql } from "./sqlLayout";
import type { FormatSettings } from "./formatSettings";

export type { FormatDialect } from "./sqlTokens";
export { DEFAULT_FORMAT_SETTINGS, MAX_KEPT_BLANK_LINES } from "./formatSettings";
export type { FormatSettings, IndentSetting, KeywordCaseSetting } from "./formatSettings";

/** The layout step, injectable so tests can supply a deliberately broken one. */
export type LayoutFunction = (sqlText: string, dialect: FormatDialect, settings: FormatSettings) => string;

export type FormatOutcome = { ok: true; text: string } | { ok: false; reason: string };

/** The refusal for blank text; the UI stays quiet about it (an empty console needs no explanation). */
export const NOTHING_TO_FORMAT = "Nothing to format";

/**
 * Formats `sqlText` and verifies the result is the same query: the token streams (whitespace and word case
 * ignored; comments, strings, identifiers, parameters, operators compared exactly) must match.
 * On any doubt returns a refusal instead of text.
 */
export function formatSqlText(
  sqlText: string, dialect: FormatDialect, settings: FormatSettings, layout: LayoutFunction = layoutSql,
): FormatOutcome {
  if (!sqlText.trim()) return { ok: false, reason: NOTHING_TO_FORMAT };
  const originalLex = lexSql(sqlText, dialect);
  if (originalLex.unterminated) return { ok: false, reason: `Not formatted: unterminated ${originalLex.unterminated}` };

  let formattedText: string;
  try {
    formattedText = layout(sqlText, dialect, settings);
  } catch (layoutError) {
    const message = layoutError instanceof Error ? layoutError.message.split("\n")[0] : String(layoutError);
    return { ok: false, reason: `Not formatted: ${message}` };
  }

  const formattedLex = lexSql(formattedText, dialect);
  const comparison = compareTokenStreams(originalLex.tokens, formattedLex.tokens);
  if (!comparison.equal || formattedLex.unterminated) {
    return { ok: false, reason: `Not formatted: the result would change the query (${comparison.reason ?? "unterminated text"})` };
  }

  const leadingWhitespace = /^\s*/.exec(sqlText)![0];
  const trailingWhitespace = /\s*$/.exec(sqlText)![0];
  return { ok: true, text: leadingWhitespace + formattedText.trim() + trailingWhitespace };
}

/** Offset in `formattedText` that sits after the same number of non-whitespace characters as `originalOffset` in `originalText`. */
export function mapOffsetByNonWhitespace(originalText: string, formattedText: string, originalOffset: number): number {
  let nonWhitespaceBefore = 0;
  for (let position = 0; position < originalOffset && position < originalText.length; position += 1) {
    if (!/\s/.test(originalText[position])) nonWhitespaceBefore += 1;
  }
  if (nonWhitespaceBefore === 0) return 0;
  let counted = 0;
  for (let position = 0; position < formattedText.length; position += 1) {
    if (!/\s/.test(formattedText[position])) counted += 1;
    if (counted === nonWhitespaceBefore) return position + 1;
  }
  return formattedText.length;
}
