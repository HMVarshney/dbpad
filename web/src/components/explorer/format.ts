/** "just now", "5 min ago", "2 h ago", "3 d ago" for an RFC 3339 time. */
export function formatAge(isoTime: string, nowMillis: number = Date.now()): string {
  const timeMillis = Date.parse(isoTime);
  if (Number.isNaN(timeMillis)) return "";
  const elapsedSeconds = Math.max(0, Math.round((nowMillis - timeMillis) / 1000));
  if (elapsedSeconds < 45) return "just now";
  const elapsedMinutes = Math.round(elapsedSeconds / 60);
  if (elapsedMinutes < 60) return `${elapsedMinutes} min ago`;
  const elapsedHours = Math.round(elapsedMinutes / 60);
  if (elapsedHours < 48) return `${elapsedHours} h ago`;
  return `${Math.round(elapsedHours / 24)} d ago`;
}

/** 1234 -> "1.2k", 3_400_000 -> "3.4M". */
export function compactCount(count: number): string {
  if (count < 1000) return String(count);
  if (count < 1_000_000) return `${(count / 1000).toFixed(count < 10_000 ? 1 : 0).replace(/\.0$/, "")}k`;
  if (count < 1_000_000_000) return `${(count / 1_000_000).toFixed(count < 10_000_000 ? 1 : 0).replace(/\.0$/, "")}M`;
  return `${(count / 1_000_000_000).toFixed(1).replace(/\.0$/, "")}B`;
}

export interface HighlightedText { before: string; match: string; after: string }

/** Splits `text` around the first case-insensitive occurrence of the name part of `query` (text after a dot). */
export function highlightMatch(text: string, query: string): HighlightedText {
  const dotIndex = query.indexOf(".");
  const needle = (dotIndex >= 0 ? query.slice(dotIndex + 1) : query).trim().toLowerCase();
  const matchIndex = needle ? text.toLowerCase().indexOf(needle) : -1;
  if (matchIndex < 0) return { before: text, match: "", after: "" };
  return {
    before: text.slice(0, matchIndex),
    match: text.slice(matchIndex, matchIndex + needle.length),
    after: text.slice(matchIndex + needle.length),
  };
}

/** 1536 -> "1.5 KB", 3_400_000 -> "3.2 MB". */
export function formatBytes(bytes: number): string {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let amount = bytes;
  let unit = 0;
  while (amount >= 1024 && unit < units.length - 1) { amount /= 1024; unit += 1; }
  return `${unit === 0 || amount >= 100 ? Math.round(amount) : amount.toFixed(1).replace(/\.0$/, "")} ${units[unit]}`;
}
