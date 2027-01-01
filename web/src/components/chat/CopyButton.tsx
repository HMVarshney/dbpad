import { useState } from "preact/hooks";
import { Check, Copy } from "lucide-preact";
import { setClipboard } from "../../api";
import { copyText } from "../../state/explorer";

export function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    await setClipboard(text).catch(() => copyText(text));
    setCopied(true);
    setTimeout(() => setCopied(false), 1200);
  };
  return (
    <button type="button" class="btn !px-1.5 !py-0.5 text-[11px] text-fg-muted" data-testid="chat-copy" onClick={() => void copy()}>
      {copied ? <Check size={12} /> : <Copy size={12} />} {copied ? "Copied" : "Copy"}
    </button>
  );
}
