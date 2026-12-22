import { useState } from "preact/hooks";
import { Check, Copy } from "lucide-preact";
import type { CellValue } from "../types";
import { viewerText } from "./cellFormat";

interface ValueViewerProps {
  hasSelection: boolean;
  cellValue: CellValue;
  columnName: string;
}

export function ValueViewer({ hasSelection, cellValue, columnName }: ValueViewerProps) {
  const [copied, setCopied] = useState(false);
  if (!hasSelection) {
    return <div class="p-3 text-[12px] text-grid-muted">Select a cell to see its value.</div>;
  }
  const { text } = viewerText(cellValue);
  const copy = async () => {
    await navigator.clipboard.writeText(cellValue === null ? "" : text);
    setCopied(true);
    setTimeout(() => setCopied(false), 1200);
  };
  return (
    <div class="flex h-full flex-col">
      <div class="flex h-[26px] shrink-0 items-center justify-between border-b border-grid-line bg-grid-header px-2">
        <span class="truncate text-[12px] font-medium">{columnName}</span>
        <button class="btn" onClick={() => void copy()}>
          {copied ? <Check size={13} /> : <Copy size={13} />} Copy
        </button>
      </div>
      <pre
        class={`m-0 min-h-0 flex-1 overflow-auto whitespace-pre-wrap break-all p-2 font-mono text-[13px] text-grid-text ${
          cellValue === null ? "italic !text-grid-null" : ""
        }`}
      >{text}</pre>
    </div>
  );
}
