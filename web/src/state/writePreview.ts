/** The statement text shown when a run that changes data asks for confirmation (pure). */
export const MAX_PREVIEW_CHARS = 20_000;

/** Several statements are labelled with their number in the run; a huge INSERT is cut, and the preview says so. */
export function buildWritePreview(statements: readonly { number: number; text: string }[]): string {
  const previewText = statements.length === 1
    ? statements[0].text.trim()
    : statements.map((statement) => `-- #${statement.number}\n${statement.text.trim()}`).join("\n\n");
  if (previewText.length <= MAX_PREVIEW_CHARS) return previewText;
  const hiddenCount = previewText.length - MAX_PREVIEW_CHARS;
  return `${previewText.slice(0, MAX_PREVIEW_CHARS)}\n… ${hiddenCount.toLocaleString("en-US")} more characters not shown`;
}
