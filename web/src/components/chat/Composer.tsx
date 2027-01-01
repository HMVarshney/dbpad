import { Send, Square } from "lucide-preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { canAnswer, pickMention, sendChatMessage, setChatDraft, stopChatTurn, type ChatSession } from "../../state/chat";
import { mentionAtCaret } from "../../state/chatMentions";
import type { TableMatch } from "../../state/chatMentionSearch";
import { INPUT_CLASS } from "../formControls";
import { MentionPicker, useMentionSearch } from "./MentionPicker";
import { ModelSelect } from "./ModelSelect";

export function Composer({ session, onSend }: { session: ChatSession; onSend: () => void }) {
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const [caret, setCaret] = useState(0);
  const [highlighted, setHighlighted] = useState(0);
  /** Where the # is whose list the user closed. */
  const [dismissedStart, setDismissedStart] = useState(-1);
  const mention = mentionAtCaret(session.draft, Math.min(caret, session.draft.length));
  const pickerOpen = mention !== undefined && mention.start !== dismissedStart;
  const search = useMentionSearch(pickerOpen ? mention.query : undefined);
  const highlightedIndex = Math.min(highlighted, Math.max(search.matches.length - 1, 0));

  useEffect(() => textareaRef.current?.focus(), [session.key]);
  useEffect(() => setHighlighted(0), [mention?.query]);
  useEffect(() => { if (!mention) setDismissedStart(-1); }, [mention === undefined]);

  const send = () => {
    if (session.phase !== "idle" || !canAnswer(session)) return;
    onSend();
    void sendChatMessage(session.key);
  };
  const pick = (match: TableMatch) => {
    if (!mention) return;
    const textAfter = session.draft.slice(caret);
    const inserted = `${match.text}${/^\s/.test(textAfter) ? "" : " "}`;
    pickMention(session.key, `${session.draft.slice(0, mention.start)}${inserted}${textAfter}`, match.text, match.table);
    const nextCaret = mention.start + inserted.length;
    setCaret(nextCaret);
    // once the new text is in the box
    requestAnimationFrame(() => { textareaRef.current?.focus(); textareaRef.current?.setSelectionRange(nextCaret, nextCaret); });
  };
  /** True when the key was for the list. */
  const handlePickerKey = (keyboardEvent: KeyboardEvent): boolean => {
    if (!pickerOpen) return false;
    if (keyboardEvent.key === "Escape") {
      setDismissedStart(mention.start);
      return true;
    }
    if (search.matches.length === 0) return false;
    if (keyboardEvent.key === "ArrowDown" || keyboardEvent.key === "ArrowUp") {
      const step = keyboardEvent.key === "ArrowDown" ? 1 : -1;
      setHighlighted((highlightedIndex + step + search.matches.length) % search.matches.length);
      return true;
    }
    if ((keyboardEvent.key === "Enter" && !keyboardEvent.shiftKey) || keyboardEvent.key === "Tab") {
      pick(search.matches[highlightedIndex]);
      return true;
    }
    return false;
  };
  const followCaret = () => setCaret(textareaRef.current?.selectionStart ?? 0);
  return (
    <div class="relative space-y-1 border-t border-line p-2">
      {pickerOpen && (
        <MentionPicker
          query={mention.query} search={search} highlighted={highlightedIndex} onPick={pick}
          onKeepPartial={() => setDismissedStart(mention.start)}
        />
      )}
      {session.errorMessage && session.load === "loaded" && <div class="text-[12px] text-danger" role="alert">{session.errorMessage}</div>}
      <textarea
        ref={textareaRef} rows={3} class={`${INPUT_CLASS} block resize-none`} placeholder="Ask about your data… # for a table"
        aria-label="Message" data-testid="chat-input" value={session.draft}
        aria-controls={pickerOpen ? "mention-options" : undefined}
        aria-activedescendant={pickerOpen && search.matches.length > 0 ? `mention-option-${highlightedIndex}` : undefined}
        onInput={(inputEvent) => { setChatDraft(session.key, inputEvent.currentTarget.value); followCaret(); }}
        onSelect={followCaret} onKeyUp={followCaret} onClick={followCaret}
        onBlur={() => { if (mention) setDismissedStart(mention.start); }}
        onKeyDown={(keyboardEvent) => {
          // Enter that commits an input method composition (WebKit reports it as key code 229)
          if (keyboardEvent.isComposing || keyboardEvent.keyCode === 229) return;
          if (handlePickerKey(keyboardEvent)) {
            keyboardEvent.preventDefault();
            keyboardEvent.stopPropagation();
            return;
          }
          if (keyboardEvent.key !== "Enter" || keyboardEvent.shiftKey) return;
          keyboardEvent.preventDefault();
          send();
        }}
      />
      <div class="flex items-start justify-between gap-2">
        <ModelSelect session={session} />
        {session.phase === "idle" ? (
          <button
            type="button" class="btn-primary" data-testid="chat-send" onClick={send}
            disabled={!session.draft.trim() || session.load !== "loaded" || !canAnswer(session)}
          >
            <Send size={13} /> Send
          </button>
        ) : (
          <button
            type="button" class="btn-secondary" data-testid="chat-stop" disabled={session.phase === "stopping"}
            onClick={() => void stopChatTurn(session.key)}
          >
            <Square size={13} /> {session.phase === "stopping" ? "Stopping…" : "Stop"}
          </button>
        )}
      </div>
    </div>
  );
}
