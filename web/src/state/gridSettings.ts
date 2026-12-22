import { signal } from "@preact/signals";

const STORAGE_KEY = "dbpad.grid";

interface PersistedGridSettings {
  showColumnTypesInHeader?: boolean;
}

function loadSettings(): PersistedGridSettings {
  try {
    const rawText = localStorage.getItem(STORAGE_KEY);
    return rawText ? (JSON.parse(rawText) as PersistedGridSettings) : {};
  } catch {
    return {};
  }
}

/** "Show column types in header" (⚙ grid menu); off by default, the type is then in the header tooltip. */
export const showColumnTypesInHeader = signal<boolean>(loadSettings().showColumnTypesInHeader === true);

export function setShowColumnTypesInHeader(show: boolean): void {
  showColumnTypesInHeader.value = show;
  localStorage.setItem(STORAGE_KEY, JSON.stringify({ showColumnTypesInHeader: show } satisfies PersistedGridSettings));
}
