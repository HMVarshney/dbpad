import { signal } from "@preact/signals";
import type { ConsoleInfo } from "../types";

/** "Open console list…": a small filterable picker of one connection's saved consoles. */
export const consolePicker = signal<{ profileId: string } | null>(null);

/** Rename… from the Consoles list: a small dialog with the name field and an inline error. */
export const renameConsoleDialog = signal<{ profileId: string; console: ConsoleInfo } | null>(null);
