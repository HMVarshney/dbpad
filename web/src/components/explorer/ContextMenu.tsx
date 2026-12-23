import { signal } from "@preact/signals";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

export interface ContextMenuItem {
  label: string;
  onSelect: () => void;
  disabled?: boolean;
  /** Tooltip, e.g. why the item is disabled. */
  title?: string;
  /** Draws a divider above this item. */
  separatorBefore?: boolean;
}

interface ContextMenuState { x: number; y: number; items: ContextMenuItem[] }

export const contextMenu = signal<ContextMenuState | null>(null);

export function showContextMenu(mouseEvent: MouseEvent, items: ContextMenuItem[]): void {
  mouseEvent.preventDefault();
  mouseEvent.stopPropagation();
  contextMenu.value = { x: mouseEvent.clientX, y: mouseEvent.clientY, items };
}

/** The same menu, opened below the toolbar button that was clicked. */
export function showButtonMenu(mouseEvent: MouseEvent, items: ContextMenuItem[]): void {
  const buttonBounds = (mouseEvent.currentTarget as HTMLElement).getBoundingClientRect();
  showContextMenu(mouseEvent, items);
  contextMenu.value = { x: buttonBounds.left, y: buttonBounds.bottom + 4, items };
}

export function closeContextMenu(): void {
  contextMenu.value = null;
}

/** The one open context menu; closes on any outside click, Esc, scroll, resize or blur. */
export function ContextMenu() {
  const menuState = contextMenu.value;
  const menuRef = useRef<HTMLDivElement>(null);
  const [position, setPosition] = useState({ x: 0, y: 0 });

  useLayoutEffect(() => {
    if (!menuState || !menuRef.current) return;
    const menuBounds = menuRef.current.getBoundingClientRect();
    setPosition({
      x: Math.max(0, Math.min(menuState.x, window.innerWidth - menuBounds.width - 4)),
      y: Math.max(0, Math.min(menuState.y, window.innerHeight - menuBounds.height - 4)),
    });
  }, [menuState]);

  useEffect(() => {
    if (!menuState) return undefined;
    const closeOnOutsidePointer = (pointerEvent: PointerEvent) => {
      if (menuRef.current?.contains(pointerEvent.target as Node)) return;
      closeContextMenu();
    };
    const closeOnEscape = (keyboardEvent: KeyboardEvent) => {
      if (keyboardEvent.key !== "Escape") return;
      keyboardEvent.stopPropagation();
      closeContextMenu();
    };
    window.addEventListener("pointerdown", closeOnOutsidePointer, true);
    window.addEventListener("keydown", closeOnEscape, true);
    window.addEventListener("resize", closeContextMenu);
    window.addEventListener("blur", closeContextMenu);
    window.addEventListener("wheel", closeContextMenu, { passive: true });
    return () => {
      window.removeEventListener("pointerdown", closeOnOutsidePointer, true);
      window.removeEventListener("keydown", closeOnEscape, true);
      window.removeEventListener("resize", closeContextMenu);
      window.removeEventListener("blur", closeContextMenu);
      window.removeEventListener("wheel", closeContextMenu);
    };
  }, [menuState]);

  if (!menuState) return null;
  return (
    <div
      ref={menuRef}
      role="menu"
      data-testid="context-menu"
      class="fixed z-50 min-w-[190px] popup py-1"
      style={{ left: position.x, top: position.y }}
      onContextMenu={(mouseEvent) => mouseEvent.preventDefault()}
    >
      {menuState.items.map((item) => (
        <div key={item.label}>
          {item.separatorBefore && <div class="my-1 border-t border-line" />}
          <button
            role="menuitem"
            disabled={item.disabled}
            title={item.title}
            class="block w-[calc(100%-8px)] mx-1 rounded px-2 py-1 text-left hover:bg-selection disabled:opacity-40 disabled:hover:bg-transparent disabled:hover:text-fg"
            onClick={() => { closeContextMenu(); item.onSelect(); }}
          >
            {item.label}
          </button>
        </div>
      ))}
    </div>
  );
}
