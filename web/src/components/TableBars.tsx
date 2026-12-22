import { useEffect, useState } from "preact/hooks";
import { ArrowDownUp, Funnel, X } from "lucide-preact";
import { runTableTab } from "../state/runner";
import { runtimeFor, type EditorTab } from "../state/store";

/** The WHERE and ORDER BY bars of a table tab (free text, Enter re-queries). The column-filter popover writes into the WHERE text. */
export function TableBars({ editorTab }: { editorTab: EditorTab }) {
  const spec = editorTab.table;
  const [draftWhere, setDraftWhere] = useState(spec?.where ?? "");
  const [draftOrderBy, setDraftOrderBy] = useState(spec?.orderBy ?? "");
  // header sort, FK navigation and restored state change the committed text behind the drafts
  useEffect(() => setDraftWhere(spec?.where ?? ""), [spec?.where]);
  useEffect(() => setDraftOrderBy(spec?.orderBy ?? ""), [spec?.orderBy]);
  if (!spec) return null;
  const isRunning = runtimeFor(editorTab.id).runningQueryId.value !== null;

  const apply = () => {
    if (isRunning) return;
    void runTableTab(editorTab, { where: draftWhere.trim(), orderBy: draftOrderBy.trim() });
  };
  const handleKeyDown = (keyboardEvent: KeyboardEvent) => {
    if (keyboardEvent.key === "Enter") {
      keyboardEvent.preventDefault();
      apply();
    } else if (keyboardEvent.key === "Escape") {
      keyboardEvent.preventDefault();
      setDraftWhere(spec.where);
      setDraftOrderBy(spec.orderBy);
    }
  };
  const barInput = (label: string, testId: string, value: string, onValueChange: (text: string) => void, committedValue: string) => {
    const LeadingIcon = label === "WHERE" ? Funnel : ArrowDownUp;
    return (
      <div class={`flex min-w-0 items-center gap-1.5 px-2 ${label === "WHERE" ? "flex-[3]" : "flex-1"}`}>
        <LeadingIcon size={12} class="shrink-0 text-grid-muted" />
        <span class="shrink-0 font-mono text-[12px] text-grid-keyword">{label}</span>
        <input autoCapitalize="off" autoCorrect="off" spellcheck={false} autocomplete="off"
          class="min-w-0 flex-1 bg-transparent py-0.5 font-mono text-[12px] text-grid-text outline-none placeholder:text-grid-null"
          data-testid={testId}
          placeholder={label === "WHERE" ? "id = 5 AND status = 'open'" : "created_at DESC, id"}
          value={value}
          disabled={isRunning}
          onInput={(inputEvent) => onValueChange(inputEvent.currentTarget.value)}
          onKeyDown={handleKeyDown}
        />
        {(value !== "" || committedValue !== "") && (
          <button
            class="btn !p-0.5" title={`Clear ${label}`} data-testid={`${testId}-clear`} disabled={isRunning}
            onClick={() => {
              onValueChange("");
              if (committedValue !== "") {
                void runTableTab(editorTab, label === "WHERE" ? { where: "" } : { orderBy: "" });
              }
            }}
          >
            <X size={12} />
          </button>
        )}
      </div>
    );
  };
  return (
    <div data-testid="table-bars">
      <div class="flex h-6 shrink-0 items-stretch divide-x divide-grid-line border-b border-grid-line bg-grid-bg">
        {barInput("WHERE", "table-where", draftWhere, setDraftWhere, spec.where)}
        {barInput("ORDER BY", "table-orderby", draftOrderBy, setDraftOrderBy, spec.orderBy)}
      </div>
    </div>
  );
}
