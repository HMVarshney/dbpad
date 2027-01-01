import { CircleAlert, CircleCheck, CircleSlash, LoaderCircle } from "lucide-preact";
import { useState } from "preact/hooks";
import type { ChatToolCall } from "../../state/chatTranscript";
import { CopyButton } from "./CopyButton";
import { outcomeOf, toolLabel } from "./toolText";

function StatusIcon({ toolCall }: { toolCall: ChatToolCall }) {
  if (toolCall.status === "running") return <LoaderCircle size={12} class="shrink-0 animate-spin text-link" aria-label="Running" />;
  if (toolCall.status === "interrupted") return <CircleSlash size={12} class="shrink-0 text-fg-muted" aria-label="Interrupted" />;
  return toolCall.error
    ? <CircleAlert size={12} class="shrink-0 text-danger" aria-label="Failed" />
    : <CircleCheck size={12} class="shrink-0 text-success" aria-label="Finished" />;
}

export function ToolCallRow({ toolCall }: { toolCall: ChatToolCall }) {
  const [expanded, setExpanded] = useState(false);
  const isLong = toolCall.sql.length > 100 || toolCall.sql.split("\n").length > 3;
  return (
    <div class="rounded border border-line bg-bg-2 px-2 py-1 text-[12px]" data-testid="chat-tool">
      <div class="flex items-center gap-1.5">
        <StatusIcon toolCall={toolCall} />
        <span class="shrink-0">{toolLabel(toolCall.name)}</span>
        {toolCall.detail && <span class="truncate font-mono text-[11px]" title={toolCall.detail}>{toolCall.detail}</span>}
        <span class="min-w-0 truncate text-fg-muted" title={toolCall.database}>{toolCall.connection}</span>
        {toolCall.production && (
          <span class="shrink-0 rounded bg-dangerSolid px-1.5 py-px text-[10px] font-semibold uppercase text-white">prod</span>
        )}
        {toolCall.status === "finished" && <span class="ml-auto shrink-0 whitespace-nowrap text-fg-muted">{outcomeOf(toolCall)}</span>}
      </div>
      {toolCall.sql && (
        <div class="mt-1">
          <pre class={`m-0 whitespace-pre-wrap break-all font-mono text-[11px] text-fg-muted ${expanded ? "" : "line-clamp-3"}`}>{toolCall.sql}</pre>
          <div class="flex justify-end">
            {isLong && (
              <button type="button" class="btn !px-1.5 !py-0.5 text-[11px] text-fg-muted" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
                {expanded ? "Show less" : "Show all"}
              </button>
            )}
            <CopyButton text={toolCall.sql} />
          </div>
        </div>
      )}
      {toolCall.error && <div class="mt-0.5 whitespace-pre-wrap break-words text-danger">{toolCall.error}</div>}
      {toolCall.incomplete && <div class="mt-0.5 break-words text-warning">{toolCall.incomplete}</div>}
    </div>
  );
}
