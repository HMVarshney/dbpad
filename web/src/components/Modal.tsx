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
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/50"
      onMouseDown={(mouseEvent) => { if (mouseEvent.target === mouseEvent.currentTarget) onClose(); }}
      onKeyDown={(keyboardEvent) => { if (keyboardEvent.key === "Escape") onClose(); }}
    >
      <div class={`${extraWide ? "w-[1100px] max-w-[96vw]" : wide ? "w-[720px] max-w-[92vw]" : "w-96"} popup`} role="dialog" aria-label={title}>
        <div class="flex items-center justify-between px-5 pb-1 pt-4">
          <span class="text-[15px] font-semibold">{title}</span>
          <button class="btn !p-0.5" onClick={onClose} aria-label="Close"><X size={14} /></button>
        </div>
        <div class="px-5 pb-5 pt-2">{children}</div>
      </div>
    </div>
  );
}
