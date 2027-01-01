import { useState } from "preact/hooks";
import { chatStatus, setChatKey, setUseClaudeCode } from "../../state/chat";
import { needsNoKey, providerHasKey, providerName } from "../../state/chatList";
import { ChoiceBar, INPUT_CLASS } from "../formControls";

/** Where each provider's keys are made; shown as plain text. */
const KEY_PAGES: Record<string, string> = {
  anthropic: "https://platform.claude.com/settings/keys",
  openai: "https://platform.openai.com/api-keys",
};

/**
 * Adds or replaces one provider's API key, or turns on Claude Code, which needs none. The saved key is never shown.
 * Without `fixedProvider` (no provider has a key yet) the user picks the provider first.
 */
export function ChatKeyForm({ fixedProvider, onDone }: { fixedProvider?: string; onDone: () => void }) {
  const providers = chatStatus.value?.providers ?? [];
  const [pickedProvider, setPickedProvider] = useState("");
  const [key, setKey] = useState("");
  const [saving, setSaving] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  // asked for only once dbpad could not start Claude Code by itself
  const [programPath, setProgramPath] = useState<string | undefined>(undefined);
  const provider = fixedProvider ?? (pickedProvider || providers[0]?.id || "");
  const name = providerName(providers, provider);
  const replacing = providerHasKey(providers, provider);

  const withoutKey = needsNoKey(providers, provider);

  const save = async (submitEvent: Event) => {
    submitEvent.preventDefault();
    if ((!withoutKey && !key.trim()) || saving) return;
    setSaving(true);
    setErrorMessage("");
    try {
      if (withoutKey) await setUseClaudeCode(true, programPath?.trim());
      else await setChatKey(provider, key.trim());
      setKey("");
      onDone();
    } catch (requestError) {
      setErrorMessage(requestError instanceof Error ? requestError.message : String(requestError));
      if (withoutKey) setProgramPath((typedPath) => typedPath ?? "");
    }
    setSaving(false);
  };

  return (
    <form class="flex min-h-0 flex-col gap-2 overflow-y-auto p-3" data-testid="chat-key-form" onSubmit={(submitEvent) => void save(submitEvent)}>
      <p class="m-0">Ask questions about your data in plain words. The model you choose answers by reading your data, without changing it.</p>
      {fixedProvider === undefined && (
        <ChoiceBar
          label="Provider" name="chat-provider" value={provider}
          options={providers.map((candidate) => ({ value: candidate.id, label: candidate.name }))}
          // a key typed for one provider must not be sent to another
          onChange={(providerId) => { setPickedProvider(providerId); setKey(""); setErrorMessage(""); }}
        />
      )}
      {withoutKey ? (
        <>
        <p class="m-0" data-testid="chat-claude-code-hint">
          Uses the Claude Code installed on this computer, with the account you are signed in to there. No API key is needed; questions count towards your Claude plan's limits. It gets only dbpad's read-only tools, and none of your Claude Code settings.
        </p>
        {programPath !== undefined && (
          <label class="flex flex-col gap-1">
            <span class="text-fg-muted">Path of Claude Code (empty = look for it)</span>
            <input
              type="text" class={INPUT_CLASS} value={programPath} autocomplete="off" autoCapitalize="off" autoCorrect="off" spellcheck={false}
              data-testid="claude-code-path" onInput={(inputEvent) => setProgramPath(inputEvent.currentTarget.value)}
            />
          </label>
        )}
        </>
      ) : (
      <label class="flex flex-col gap-1">
        <span class="text-fg-muted">{replacing ? `New ${name} API key` : `${name} API key`}</span>
        <input
          type="password" class={INPUT_CLASS} value={key} autocomplete="off" autoCapitalize="off" autoCorrect="off" spellcheck={false}
          data-testid="chat-key-input" onInput={(inputEvent) => setKey(inputEvent.currentTarget.value)}
        />
      </label>
      )}
      {KEY_PAGES[provider] && (
        <p class="m-0 select-text break-all text-[12px] text-fg-muted">Create a key at {KEY_PAGES[provider]}</p>
      )}
      <p class="m-0 text-[12px] text-fg-muted">
        Questions and the data read to answer them are sent to {withoutKey ? "Anthropic" : "the provider of the model you choose, which bills your account there"}. Chats are saved on this computer until you delete them.
      </p>
      {errorMessage && <div class="break-words text-danger" role="alert">{errorMessage}</div>}
      <div class="flex justify-end gap-2">
        {fixedProvider !== undefined && <button type="button" class="btn-secondary" onClick={onDone}>Cancel</button>}
        <button type="submit" class="btn-primary" disabled={(!withoutKey && !key.trim()) || saving}>
          {withoutKey ? (saving ? "Checking…" : `Use ${name}`) : (saving ? "Saving…" : "Save")}
        </button>
      </div>
    </form>
  );
}
