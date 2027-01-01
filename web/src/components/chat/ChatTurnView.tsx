import { LoaderCircle } from "lucide-preact";
import { acceptsSql, aiConnections, chooseConsoleTarget, type ConsoleTarget } from "../../state/chatConsole";
import { isAwaitingOutput, type ChatTurn } from "../../state/chatTranscript";
import { startNewConsole } from "../../state/consoles";
import { activeTab, findProfile, profiles } from "../../state/store";
import { showButtonMenu } from "../explorer/ContextMenu";
import { Markdown } from "./Markdown";
import { ToolCallRow } from "./ToolCallRow";

async function openConsole(target: ConsoleTarget, sqlText: string): Promise<void> {
  const profile = findProfile(target.profileId);
  if (profile) await startNewConsole(profile, target.database || undefined, sqlText);
}

/** Creates a console with the text; never runs it. */
function openSqlInConsole(turn: ChatTurn, partIndex: number, mouseEvent: MouseEvent, sqlText: string): void {
  const target = chooseConsoleTarget({ parts: turn.parts, partIndex, profiles: profiles.peek(), activeTab: activeTab() });
  if (target) {
    void openConsole(target, sqlText);
    return;
  }
  const sqlConnections = aiConnections(profiles.peek()).filter((profile) => acceptsSql(profile.kind));
  showButtonMenu(mouseEvent, sqlConnections.map((profile) => ({
    label: profile.name,
    onSelect: () => { void openConsole({ profileId: profile.id, database: "" }, sqlText); },
  })));
}

export function ChatTurnView({ turn }: { turn: ChatTurn }) {
  const notKept = turn.status === "failed" || turn.status === "stopped";
  return (
    <div class="space-y-2" data-testid="chat-turn" data-status={turn.status}>
      <div class={`ml-6 whitespace-pre-wrap break-words rounded-lg bg-selection px-2.5 py-1.5 ${notKept ? "opacity-60" : ""}`} data-testid="chat-question">
        {turn.userText}
      </div>
      <div class={`space-y-2 ${notKept ? "opacity-60" : ""}`}>
        {turn.parts.map((part, partIndex) => (part.kind === "text"
          ? <Markdown key={partIndex} text={part.text} onOpenInConsole={(mouseEvent, sqlText) => openSqlInConsole(turn, partIndex, mouseEvent, sqlText)} />
          : <ToolCallRow key={part.toolCall.id} toolCall={part.toolCall} />))}
      </div>
      {isAwaitingOutput(turn) && (
        <div class="flex items-center gap-1.5 text-fg-muted" role="status" data-testid="chat-working">
          <LoaderCircle size={13} class="animate-spin" /> Working…
        </div>
      )}
      {turn.notice && <div class="text-[12px] text-warning" data-testid="chat-notice">{turn.notice}</div>}
      {turn.status === "stopped" && <div class="text-[12px] text-fg-muted" data-testid="chat-not-kept">Stopped. Not kept in the chat.</div>}
      {turn.status === "failed" && (
        <div class="text-[12px]" data-testid="chat-not-kept">
          <div class="break-words text-danger" role="alert">{turn.errorMessage}</div>
          <div class="text-fg-muted">Not kept in the chat.</div>
        </div>
      )}
    </div>
  );
}
