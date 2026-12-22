export type KeywordCaseSetting = "upper" | "lower" | "preserve";
export type IndentSetting = "2" | "4" | "tab";

export interface FormatSettings {
  keywordCase: KeywordCaseSetting;
  indent: IndentSetting;
  /**
   * Minimum number of blank lines between statements. Blank lines already in the text are kept (up to
   * MAX_KEPT_BLANK_LINES), like DataGrip, so 0 means "do not add any".
   */
  linesBetweenStatements: number;
}

/** DataGrip's own defaults: 4-space indent, upper-case keywords, no blank lines added between statements. */
export const DEFAULT_FORMAT_SETTINGS: FormatSettings = { keywordCase: "upper", indent: "4", linesBetweenStatements: 0 };

/** Most blank lines kept between two statements when the text already has them. */
export const MAX_KEPT_BLANK_LINES = 2;
