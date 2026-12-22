interface SplitterProps {
  /** Receives the pointer movement along the drag axis (deltaY for "horizontal", deltaX for "vertical"). */
  onDrag: (delta: number) => void;
  onDragEnd?: () => void;
  /** "horizontal" = a bar between stacked panes (default); "vertical" = a bar between side-by-side panes. */
  orientation?: "horizontal" | "vertical";
}

/** Drag handle between two panes. */
export function Splitter({ onDrag, onDragEnd, orientation = "horizontal" }: SplitterProps) {
  const isVertical = orientation === "vertical";
  const startDrag = (pointerEvent: PointerEvent) => {
    pointerEvent.preventDefault();
    let lastPosition = isVertical ? pointerEvent.clientX : pointerEvent.clientY;
    const move = (moveEvent: PointerEvent) => {
      const position = isVertical ? moveEvent.clientX : moveEvent.clientY;
      onDrag(position - lastPosition);
      lastPosition = position;
    };
    const stop = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", stop);
      onDragEnd?.();
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", stop);
  };
  return (
    <div
      data-testid={isVertical ? "sidebar-splitter" : undefined}
      class={isVertical
        ? "relative z-10 w-px shrink-0 cursor-col-resize bg-line before:absolute before:-left-1 before:-right-1 before:inset-y-0 hover:bg-accent"
        : "relative z-10 h-px shrink-0 cursor-row-resize bg-line before:absolute before:-bottom-1 before:-top-1 before:inset-x-0 hover:bg-accent"}
      onPointerDown={startDrag}
    />
  );
}
