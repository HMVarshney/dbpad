import { useEffect, useRef, useState } from "preact/hooks";
import { ChevronDown, WandSparkles } from "lucide-preact";
import {
  formatNotices, formatSettings, INDENT_OPTIONS, KEYWORD_CASE_OPTIONS, updateFormatSettings,
} from "../../state/format";
import type { EditorTab } from "../../state/store";
import { dialectOfTab, reformatTab } from "./formatCommand";
import type { IndentSetting, KeywordCaseSetting } from "./formatSql";

/** Toolbar "Reformat SQL" button, a ▾ settings popover and the small refusal message. */
export function FormatControl({ editorTab }: { editorTab: EditorTab }) {
  const [settingsOpen, setSettingsOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const isMac = navigator.platform.includes("Mac");
  const shortcutLabel = isMac ? "⌥⌘L" : "Ctrl+Alt+L";
  const settings = formatSettings.value;
  const notice = formatNotices.value[editorTab.id];
  const supported = dialectOfTab(editorTab) !== undefined;

  useEffect(() => {
    if (!settingsOpen) return undefined;
    const closeOnOutsidePointer = (pointerEvent: PointerEvent) => {
      if (!containerRef.current?.contains(pointerEvent.target as Node)) setSettingsOpen(false);
    };
    const closeOnEscape = (keyEvent: KeyboardEvent) => { if (keyEvent.key === "Escape") setSettingsOpen(false); };
    document.addEventListener("pointerdown", closeOnOutsidePointer);
    document.addEventListener("keydown", closeOnEscape);
    return () => {
      document.removeEventListener("pointerdown", closeOnOutsidePointer);
      document.removeEventListener("keydown", closeOnEscape);
    };
  }, [settingsOpen]);

  return (
    <div ref={containerRef} class="relative flex items-center">
      <button
        class="btn !rounded-r-none" disabled={!supported} data-testid="format-button"
        title={`Reformat SQL (${shortcutLabel})`}
        onClick={() => void reformatTab(editorTab)}
      >
        <WandSparkles size={14} /> Format
      </button>
      <button
        class="btn !rounded-l-none !px-1" aria-label="Format settings" data-testid="format-settings-button"
        title="Format settings" onClick={() => setSettingsOpen(!settingsOpen)}
      >
        <ChevronDown size={12} />
      </button>
      {settingsOpen && (
        <div
          class="absolute left-0 top-full z-50 mt-1 flex w-56 flex-col gap-2 rounded border border-line bg-bg-1 p-2 shadow-lg"
          data-testid="format-settings"
        >
          <label class="flex items-center justify-between gap-2 text-fg-muted">
            Keyword case
            <select
              data-testid="format-keyword-case"
              class="rounded border border-line bg-bg-0 px-1 py-0.5 text-fg" value={settings.keywordCase}
              onChange={(changeEvent) => updateFormatSettings({ keywordCase: changeEvent.currentTarget.value as KeywordCaseSetting })}
            >
              {KEYWORD_CASE_OPTIONS.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
          <label class="flex items-center justify-between gap-2 text-fg-muted">
            Indent
            <select
              data-testid="format-indent"
              class="rounded border border-line bg-bg-0 px-1 py-0.5 text-fg" value={settings.indent}
              onChange={(changeEvent) => updateFormatSettings({ indent: changeEvent.currentTarget.value as IndentSetting })}
            >
              {INDENT_OPTIONS.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
          <label class="flex items-center justify-between gap-2 text-fg-muted">
            Lines between statements
            <input
              data-testid="format-lines" type="number" min={0} max={3}
              class="w-12 rounded border border-line bg-bg-0 px-1 py-0.5 text-fg" value={settings.linesBetweenStatements}
              onChange={(changeEvent) => {
                const blankLines = Math.floor(Number(changeEvent.currentTarget.value));
                if (blankLines >= 0 && blankLines <= 3) updateFormatSettings({ linesBetweenStatements: blankLines });
              }}
            />
          </label>
        </div>
      )}
      {notice && (
        <span class="ml-2 max-w-[360px] truncate text-amber-300" role="status" title={notice} data-testid="format-notice">
          {notice}
        </span>
      )}
    </div>
  );
}
