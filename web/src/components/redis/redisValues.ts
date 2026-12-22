// Pure display helpers of the Redis UI: TTL, sizes, hex.

const MS_PER_SECOND = 1000;
const SECONDS_PER_MINUTE = 60;
const SECONDS_PER_HOUR = 3600;
const SECONDS_PER_DAY = 86400;

/** `ttlMs` of a key: -1 = no expiry, -2 = the key is gone; anything else is the time left. */
export function isExpiringTtl(ttlMs: number): boolean {
  return ttlMs >= 0;
}

/** One unit, rounded down: `45s`, `23m`, `5h`, `3d`. Empty for keys without expiry (the tree shows nothing for them). */
export function formatTtlCompact(ttlMs: number): string {
  if (!isExpiringTtl(ttlMs)) return "";
  const seconds = Math.floor(ttlMs / MS_PER_SECOND);
  if (seconds < SECONDS_PER_MINUTE) return seconds === 0 && ttlMs > 0 ? `${ttlMs}ms` : `${seconds}s`;
  if (seconds < SECONDS_PER_HOUR) return `${Math.floor(seconds / SECONDS_PER_MINUTE)}m`;
  if (seconds < SECONDS_PER_DAY) return `${Math.floor(seconds / SECONDS_PER_HOUR)}h`;
  return `${Math.floor(seconds / SECONDS_PER_DAY)}d`;
}

/** Up to two units: `1h 5m`, `23m 4s`, `2d 3h`; `no expiry` / `gone` for the negative sentinels. */
export function formatTtlLong(ttlMs: number): string {
  if (ttlMs === -1) return "no expiry";
  if (ttlMs < 0) return "gone";
  const seconds = Math.floor(ttlMs / MS_PER_SECOND);
  if (seconds < SECONDS_PER_MINUTE) return seconds === 0 && ttlMs > 0 ? `${ttlMs} ms` : `${seconds}s`;
  const days = Math.floor(seconds / SECONDS_PER_DAY);
  const hours = Math.floor((seconds % SECONDS_PER_DAY) / SECONDS_PER_HOUR);
  const minutes = Math.floor((seconds % SECONDS_PER_HOUR) / SECONDS_PER_MINUTE);
  const remainingSeconds = seconds % SECONDS_PER_MINUTE;
  if (days > 0) return hours > 0 ? `${days}d ${hours}h` : `${days}d`;
  if (hours > 0) return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`;
  return remainingSeconds > 0 ? `${minutes}m ${remainingSeconds}s` : `${minutes}m`;
}

export type TtlInput = { op: "persist" } | { op: "expire"; ttlMs: number } | { error: string };

const TTL_UNIT_SECONDS: Record<string, number> = {
  s: 1, m: SECONDS_PER_MINUTE, h: SECONDS_PER_HOUR, d: SECONDS_PER_DAY,
};
const NO_EXPIRY_WORDS = new Set(["", "no expiry", "none", "no", "persist", "never", "-1"]);

/** What the user typed in the TTL editor: seconds (`90`), a unit (`5m`, `2h`, `1d`) or "no expiry". */
export function parseTtlInput(inputText: string): TtlInput {
  const normalizedText = inputText.trim().toLowerCase();
  if (NO_EXPIRY_WORDS.has(normalizedText)) return { op: "persist" };
  const match = /^(\d+(?:\.\d+)?)\s*([smhd]?)$/.exec(normalizedText);
  if (!match) return { error: "Enter seconds (90), a duration (5m, 2h, 1d) or \"no expiry\"." };
  const seconds = Number(match[1]) * TTL_UNIT_SECONDS[match[2] || "s"];
  const ttlMs = Math.round(seconds * MS_PER_SECOND);
  if (ttlMs <= 0) return { error: "The TTL must be above zero; use \"no expiry\" to keep the key forever." };
  return { op: "expire", ttlMs };
}

/** `1.2 MiB`, `340 B`. */
export function formatBytes(byteCount: number): string {
  if (byteCount < 1024) return `${byteCount} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let size = byteCount / 1024;
  let unitIndex = 0;
  while (size >= 1024 && unitIndex < units.length - 1) { size /= 1024; unitIndex += 1; }
  return `${size >= 100 ? Math.round(size) : size.toFixed(1)} ${units[unitIndex]}`;
}

/** The unit word of a key's `length` for its type. */
export function lengthLabel(keyType: string, length: number): string {
  const noun = { string: "bytes", hash: "fields", list: "elements", set: "members", zset: "members", stream: "entries" }[keyType];
  return noun ? `${length.toLocaleString("en-US")} ${noun}` : `${length.toLocaleString("en-US")}`;
}

const HEX_ESCAPE_PATTERN = /^\\x(?:[0-9a-fA-F]{2})*$/;

/** The server sends values that are not valid UTF-8 as `\x…` hex text; such a value must never be written back as text. */
export function isServerHexValue(value: string): boolean {
  return value.length > 0 && HEX_ESCAPE_PATTERN.test(value);
}

const HEX_DUMP_MAX_BYTES = 4096;

/** Canonical hex dump (offset, 16 bytes, ASCII) of the UTF-8 bytes of `text`, capped at 4 KiB. */
export function hexDump(text: string): string {
  const bytes = isServerHexValue(text)
    ? Uint8Array.from((text.slice(2).match(/../g) ?? []).map((pair) => Number.parseInt(pair, 16)))
    : new TextEncoder().encode(text);
  const shownBytes = bytes.slice(0, HEX_DUMP_MAX_BYTES);
  const lines: string[] = [];
  for (let offset = 0; offset < shownBytes.length; offset += 16) {
    const lineBytes = Array.from(shownBytes.slice(offset, offset + 16));
    const hexColumns = lineBytes.map((byte) => byte.toString(16).padStart(2, "0")).join(" ").padEnd(47, " ");
    const asciiColumn = lineBytes.map((byte) => (byte >= 32 && byte < 127 ? String.fromCharCode(byte) : ".")).join("");
    lines.push(`${offset.toString(16).padStart(8, "0")}  ${hexColumns}  ${asciiColumn}`);
  }
  if (bytes.length > shownBytes.length) lines.push(`… ${(bytes.length - shownBytes.length).toLocaleString("en-US")} more bytes`);
  return lines.join("\n");
}

/** Pretty-printed JSON when the text is a JSON object or array, else undefined. */
export function prettyJsonOf(text: string): string | undefined {
  const trimmedText = text.trim();
  if (!/^[{[]/.test(trimmedText)) return undefined;
  try {
    return JSON.stringify(JSON.parse(trimmedText), null, 2);
  } catch {
    return undefined;
  }
}
