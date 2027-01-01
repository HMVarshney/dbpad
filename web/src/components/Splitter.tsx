interface SplitterProps {
  /** Receives the pointer movement along the drag axis (deltaY for "horizontal", deltaX for "vertical"). */
  onDrag: (delta: number) => void;
  onDragEnd?: () => void;
  /** "horizontal" = a bar between stacked panes (default); "vertical" = a bar between side-by-side panes. */
  orientation?: "horizontal" | "vertical";
  testId?: string;
}

/** Drag handle between two panes. */
export function Splitter({ onDrag, onDragEnd, orientation = "horizontal", testId }: SplitterProps) {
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
      data-testid={testId ?? (isVertical ? "sidebar-splitter" : undefined)}
      class={isVertical
        ? "relative z-10 w-2 shrink-0 cursor-col-resize before:absolute before:inset-y-3 before:left-[3px] before:w-0.5 before:rounded-full before:transition-colors hover:before:bg-accent"
        : "relative z-10 h-2 shrink-0 cursor-row-resize before:absolute before:inset-x-3 before:top-[3px] before:h-0.5 before:rounded-full before:transition-colors hover:before:bg-accent"}
      onPointerDown={startDrag}
    />
  );
}
