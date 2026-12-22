import { signal } from "@preact/signals";
import {
  DEFAULT_FORMAT_SETTINGS, type FormatSettings, type IndentSetting, type KeywordCaseSetting,
} from "../components/format/formatSql";

const FORMAT_SETTINGS_STORAGE_KEY = "dbpad.format";
const NOTICE_VISIBLE_MS = 7000;
const MAX_BLANK_LINES = 3;

/** Reads persisted settings, falling back to the default for anything missing or invalid. */
export function parseFormatSettings(rawText: string | null): FormatSettings {
  if (!rawText) return DEFAULT_FORMAT_SETTINGS;
  try {
    const parsed = JSON.parse(rawText) as Partial<Record<keyof FormatSettings, unknown>>;
    const keywordCase = (["upper", "lower", "preserve"] as const).find((option) => option === parsed.keywordCase);
    const indent = (["2", "4", "tab"] as const).find((option) => option === parsed.indent);
    const blankLines = typeof parsed.linesBetweenStatements === "number" ? Math.floor(parsed.linesBetweenStatements) : NaN;
    return {
      keywordCase: keywordCase ?? DEFAULT_FORMAT_SETTINGS.keywordCase,
      indent: indent ?? DEFAULT_FORMAT_SETTINGS.indent,
      linesBetweenStatements: blankLines >= 0 && blankLines <= MAX_BLANK_LINES ? blankLines : DEFAULT_FORMAT_SETTINGS.linesBetweenStatements,
    };
  } catch {
    return DEFAULT_FORMAT_SETTINGS;
  }
}

function readStoredSettings(): FormatSettings {
  try {
    return parseFormatSettings(localStorage.getItem(FORMAT_SETTINGS_STORAGE_KEY));
  } catch {
    return DEFAULT_FORMAT_SETTINGS;
  }
}

export const formatSettings = signal<FormatSettings>(readStoredSettings());

export function updateFormatSettings(changes: Partial<FormatSettings>): void {
  formatSettings.value = { ...formatSettings.value, ...changes };
  try {
    localStorage.setItem(FORMAT_SETTINGS_STORAGE_KEY, JSON.stringify(formatSettings.value));
  } catch {
    // storage unavailable: the setting still applies for this session
  }
}

export const KEYWORD_CASE_OPTIONS: ReadonlyArray<{ value: KeywordCaseSetting; label: string }> = [
  { value: "upper", label: "UPPER" },
  { value: "lower", label: "lower" },
  { value: "preserve", label: "Preserve" },
];

export const INDENT_OPTIONS: ReadonlyArray<{ value: IndentSetting; label: string }> = [
  { value: "2", label: "2 spaces" },
  { value: "4", label: "4 spaces" },
  { value: "tab", label: "Tab" },
];

/** Small non-blocking message per editor tab (why a format was refused); clears itself. */
export const formatNotices = signal<Record<string, string>>({});
const noticeTimers = new Map<string, ReturnType<typeof setTimeout>>();

export function setFormatNotice(tabId: string, message: string | null): void {
  clearTimeout(noticeTimers.get(tabId));
  noticeTimers.delete(tabId);
  const { [tabId]: _previous, ...otherNotices } = formatNotices.value;
  formatNotices.value = message === null ? otherNotices : { ...otherNotices, [tabId]: message };
  if (message !== null) {
    noticeTimers.set(tabId, setTimeout(() => setFormatNotice(tabId, null), NOTICE_VISIBLE_MS));
  }
}
