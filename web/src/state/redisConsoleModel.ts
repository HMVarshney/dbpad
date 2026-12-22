/** Pure helpers of the Redis console: which lines a keystroke runs. */

export interface LineRange { from: number; to: number }

function isRunnableLine(line: string): boolean {
  const trimmedLine = line.trim();
  return trimmedLine !== "" && !trimmedLine.startsWith("#");
}

/** Every non-empty line that does not start with `#`, in order (Run all). */
export function runnableCommandLines(documentText: string): string[] {
  return documentText.split("\n").map((line) => line.trim()).filter(isRunnableLine);
}

/**
 * Cmd+Enter: the commands of the selection (one per non-empty, non-comment line), or the line the cursor is on when
 * nothing is selected. A selection that ends at the very start of a line does not include that line.
 */
export function commandsAtSelection(documentText: string, selection: LineRange): string[] {
  if (selection.from === selection.to) {
    const lineStart = documentText.lastIndexOf("\n", selection.from - 1) + 1;
    const nextNewline = documentText.indexOf("\n", selection.from);
    const lineEnd = nextNewline === -1 ? documentText.length : nextNewline;
    const line = documentText.slice(lineStart, lineEnd);
    return isRunnableLine(line) ? [line.trim()] : [];
  }
  const selectedText = documentText.slice(selection.from, selection.to);
  return runnableCommandLines(selectedText);
}

/** Dangerous-command 428s ask for the connection name; this is the text of that request. */
export function dangerousCommandMessage(commandLine: string): string {
  return `${commandLine.trim().split(/\s+/)[0]?.toUpperCase() ?? "This command"} can change or block the whole server.`;
}
