import type { ComponentChildren } from "preact";
import { X } from "lucide-preact";

interface ModalProps {
  title: string;
  onClose: () => void;
  children: ComponentChildren;
  wide?: boolean;
  /** Even wider than `wide`: tables with long text. */
  extraWide?: boolean;
}

export function Modal({ title, onClose, children, wide, extraWide }: ModalProps) {
  return (
    <div
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/60"
      onMouseDown={(mouseEvent) => { if (mouseEvent.target === mouseEvent.currentTarget) onClose(); }}
      onKeyDown={(keyboardEvent) => { if (keyboardEvent.key === "Escape") onClose(); }}
    >
      <div class={`${extraWide ? "w-[1100px] max-w-[96vw]" : wide ? "w-[720px] max-w-[92vw]" : "w-96"} rounded border border-line bg-bg-2 shadow-xl`} role="dialog" aria-label={title}>
        <div class="flex items-center justify-between border-b border-line px-3 py-2">
          <span class="font-medium">{title}</span>
          <button class="btn !p-0.5" onClick={onClose} aria-label="Close"><X size={14} /></button>
        </div>
        <div class="p-3">{children}</div>
      </div>
    </div>
  );
}
