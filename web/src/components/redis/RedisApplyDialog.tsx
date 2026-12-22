import { useEffect, useState } from "preact/hooks";
import { commitRedisKeyEdits, previewRedisKeyEdits, redisKeyStateFor } from "../../state/redisKeyTab";
import { findProfile, type EditorTab } from "../../state/store";
import { Modal } from "../Modal";

/**
 * Shows the commands `edit/preview` returns and applies them. A prod connection (or a 428 from the server) asks for
 * the key name to be typed; Apply is then sent again with `confirmKey`.
 */
export function RedisApplyDialog({ editorTab, onClose }: { editorTab: EditorTab; onClose: () => void }) {
  const keyName = editorTab.redisKey?.key ?? "";
  const state = redisKeyStateFor(editorTab.id);
  const isProd = findProfile(editorTab.profileId)?.prod === true;
  const [commands, setCommands] = useState<string[] | null>(null);
  const [problem, setProblem] = useState("");
  const [serverAskedForKey, setServerAskedForKey] = useState(false);
  const [typedKey, setTypedKey] = useState("");
  const requireKey = isProd || serverAskedForKey;
  const busy = state.editBusy.value;

  useEffect(() => {
    previewRedisKeyEdits(editorTab).then(setCommands).catch((requestError: unknown) => {
      setCommands([]);
      setProblem(requestError instanceof Error ? requestError.message : String(requestError));
    });
  }, []);

  const keyConfirmed = !requireKey || typedKey === keyName;
  const canApply = commands !== null && commands.length > 0 && keyConfirmed && !busy;

  const apply = async () => {
    setProblem("");
    const outcome = await commitRedisKeyEdits(editorTab, requireKey ? typedKey : undefined);
    if (outcome.status === "applied" || outcome.status === "type-changed") onClose();
    else if (outcome.status === "confirm-required") { setServerAskedForKey(true); setProblem(outcome.message); }
    else setProblem(outcome.message);
  };

  return (
    <Modal title={requireKey ? "Apply changes to PRODUCTION" : "Preview commands"} onClose={onClose} wide>
      <div data-testid="redis-apply-dialog">
        <pre class="m-0 max-h-72 overflow-auto rounded border border-line bg-bg-0 p-2 font-mono text-[12px] text-fg" data-testid="redis-preview-commands">
          {commands === null ? "Loading…" : commands.length === 0 ? "(no commands)" : commands.join("\n")}
        </pre>
        {commands !== null && commands.length > 1 && <p class="mb-0 mt-1 text-[11px] text-fg-muted">Sent in one MULTI / EXEC.</p>}
        {requireKey && (
          <label class="mt-3 flex flex-col gap-1 text-fg-muted">
            <span>Type the key name <b class="break-all font-mono text-fg">{keyName}</b> to enable Apply</span>
            <input
              ref={(inputElement) => inputElement?.focus()} data-testid="redis-confirm-key" autoCapitalize="off" autoCorrect="off"
              spellcheck={false} autocomplete="off"
              class="rounded border border-line bg-bg-0 px-2 py-1 font-mono text-fg outline-none focus:border-accent"
              value={typedKey} onInput={(inputEvent) => setTypedKey(inputEvent.currentTarget.value)}
            />
          </label>
        )}
        {problem && <div class="mt-2 whitespace-pre-wrap text-red-400" data-testid="redis-apply-error">{problem}</div>}
        <div class="mt-3 flex justify-end gap-2">
          <button class="btn border border-line" data-testid="redis-apply-cancel" onClick={onClose}>Cancel</button>
          <button class="btn !bg-accent/80 hover:!bg-accent disabled:!bg-bg-3" data-testid="redis-apply-confirm" disabled={!canApply} onClick={() => void apply()}>
            Apply
          </button>
        </div>
      </div>
    </Modal>
  );
}
