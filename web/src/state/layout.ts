import { signal } from "@preact/signals";

const SIDEBAR_WIDTH_STORAGE_KEY = "dbpad.sidebarWidth";
export const SIDEBAR_MIN_WIDTH = 200;
export const SIDEBAR_MAX_WIDTH = 720;
const SIDEBAR_DEFAULT_WIDTH = 288;

function clampWidth(width: number): number {
  return Math.max(SIDEBAR_MIN_WIDTH, Math.min(SIDEBAR_MAX_WIDTH, width));
}

function readStoredWidth(): number {
  try {
    const storedWidth = Number(localStorage.getItem(SIDEBAR_WIDTH_STORAGE_KEY));
    return storedWidth > 0 ? clampWidth(storedWidth) : SIDEBAR_DEFAULT_WIDTH;
  } catch {
    return SIDEBAR_DEFAULT_WIDTH;
  }
}

export const sidebarWidth = signal<number>(readStoredWidth());

export function resizeSidebar(deltaX: number): void {
  sidebarWidth.value = clampWidth(sidebarWidth.value + deltaX);
}

export function persistSidebarWidth(): void {
  try { localStorage.setItem(SIDEBAR_WIDTH_STORAGE_KEY, String(sidebarWidth.value)); } catch { /* not remembered */ }
}

const CHAT_WIDTH_STORAGE_KEY = "dbpad.chatPanelWidth";
export const CHAT_PANEL_MIN_WIDTH = 320;
export const CHAT_PANEL_MAX_WIDTH = 900;
const CHAT_PANEL_DEFAULT_WIDTH = 420;
/** The chat never takes more than this share of the window, so the editor keeps room. */
const CHAT_PANEL_MAX_SHARE = 0.6;

function clampChatWidth(width: number): number {
  const maximumWidth = Math.max(CHAT_PANEL_MIN_WIDTH, Math.min(CHAT_PANEL_MAX_WIDTH, Math.floor(window.innerWidth * CHAT_PANEL_MAX_SHARE)));
  return Math.max(CHAT_PANEL_MIN_WIDTH, Math.min(maximumWidth, width));
}

function readStoredChatWidth(): number {
  try {
    const storedWidth = Number(localStorage.getItem(CHAT_WIDTH_STORAGE_KEY));
    return storedWidth > 0 ? clampChatWidth(storedWidth) : CHAT_PANEL_DEFAULT_WIDTH;
  } catch {
    return CHAT_PANEL_DEFAULT_WIDTH;
  }
}

export const chatPanelWidth = signal<number>(typeof window === "undefined" ? CHAT_PANEL_DEFAULT_WIDTH : readStoredChatWidth());

/** The panel is on the right: dragging its left edge leftwards (negative) makes it wider. */
export function resizeChatPanel(deltaX: number): void {
  chatPanelWidth.value = clampChatWidth(chatPanelWidth.value - deltaX);
}

export function persistChatPanelWidth(): void {
  try { localStorage.setItem(CHAT_WIDTH_STORAGE_KEY, String(chatPanelWidth.value)); } catch { /* not remembered */ }
}

const CONSOLES_HEIGHT_STORAGE_KEY = "dbpad.consolesPanelHeight";
export const CONSOLES_PANEL_MIN_HEIGHT = 96;
const CONSOLES_PANEL_DEFAULT_HEIGHT = 260;
/** The panel never takes more than this share of the window, so the connections tree keeps room. */
const CONSOLES_PANEL_MAX_SHARE = 0.7;

function clampConsolesHeight(height: number): number {
  const maximumHeight = Math.max(CONSOLES_PANEL_MIN_HEIGHT, Math.floor(window.innerHeight * CONSOLES_PANEL_MAX_SHARE));
  return Math.max(CONSOLES_PANEL_MIN_HEIGHT, Math.min(maximumHeight, height));
}

function readStoredConsolesHeight(): number {
  try {
    const storedHeight = Number(localStorage.getItem(CONSOLES_HEIGHT_STORAGE_KEY));
    return storedHeight > 0 ? storedHeight : CONSOLES_PANEL_DEFAULT_HEIGHT;
  } catch {
    return CONSOLES_PANEL_DEFAULT_HEIGHT;
  }
}

/** Height of the open Consoles panel's list at the bottom of the sidebar (drag its top edge). */
export const consolesPanelHeight = signal<number>(readStoredConsolesHeight());

/** `deltaY` is the pointer movement: dragging up (negative) makes the panel taller. */
export function resizeConsolesPanel(deltaY: number): void {
  consolesPanelHeight.value = clampConsolesHeight(consolesPanelHeight.value - deltaY);
}

export function persistConsolesPanelHeight(): void {
  try { localStorage.setItem(CONSOLES_HEIGHT_STORAGE_KEY, String(consolesPanelHeight.value)); } catch { /* not remembered */ }
}
