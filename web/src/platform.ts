/** Everything that differs between macOS and other systems. Components ask here, never `navigator.platform`. */
export const isMac = typeof navigator !== "undefined" && navigator.platform.includes("Mac");

/** Prefix of a Cmd (macOS) / Ctrl shortcut in tooltips: "⌘" or "Ctrl+". */
export const modifierLabel = isMac ? "⌘" : "Ctrl+";
export const shiftLabel = isMac ? "⇧" : "Shift+";
export const formatShortcutLabel = isMac ? "⌥⌘L" : "Ctrl+Alt+L";
export const linkClickLabel = isMac ? "⌘-click" : "Ctrl+click";

const isWindows = typeof navigator !== "undefined" && navigator.platform.startsWith("Win");

/** Where passwords are kept. */
export const passwordStoreName = isMac ? "Keychain" : isWindows ? "Windows Credential Manager" : "system keyring";
export const thisComputer = isMac ? "this Mac" : "this computer";

/** Where the Postgres programs are looked for, and an example of such a folder. */
export const postgresToolsPlaces = isWindows ? "Program Files\\PostgreSQL, PATH" : "Homebrew libpq, postgresql@N, Postgres.app, PATH";
export const postgresToolsExample = isWindows ? "C:\\Program Files\\PostgreSQL\\17\\bin" : "/opt/homebrew/opt/libpq/bin";
