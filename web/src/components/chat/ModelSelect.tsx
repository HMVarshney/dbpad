import {
  chatModels, chatModelsError, chatStatus, loadChatModels, selectedChoice, setChatModel, type ChatSession,
} from "../../state/chat";
import { choiceOfValue, choiceValue, modelGroups, needsNoKey, providerHasKey, providerName } from "../../state/chatList";

function ListError({ message }: { message: string }) {
  return (
    <div class="flex items-center gap-1 text-[12px] text-danger" data-testid="chat-models-error">
      <span class="min-w-0 break-words">{message}</span>
      <button type="button" class="btn !py-0 text-fg" onClick={() => void loadChatModels()}>Retry</button>
    </div>
  );
}

export function ModelSelect({ session }: { session: ChatSession }) {
  const choice = selectedChoice(session);
  const providers = chatStatus.value?.providers ?? [];
  const currentValue = choiceValue(choice);
  return (
    <div class="min-w-0">
      <select
        class="max-w-full truncate rounded border border-control bg-field px-1.5 py-1 text-[12px] disabled:opacity-60"
        aria-label="Model" data-testid="chat-model" value={currentValue} disabled={session.phase !== "idle"}
        onChange={(changeEvent) => void setChatModel(session.key, choiceOfValue(changeEvent.currentTarget.value))}
      >
        {modelGroups(chatModels.value, providers, choice).map((group) => (
          <optgroup key={group.id} label={group.name}>
            {group.models.map((model) => {
              const optionValue = choiceValue({ provider: group.id, model: model.id });
              return <option key={model.id} value={optionValue} selected={optionValue === currentValue}>{model.displayName}</option>;
            })}
          </optgroup>
        ))}
      </select>
      {chatModelsError.value && <ListError message={chatModelsError.value} />}
      {chatModels.value.filter((group) => group.error).map((group) => (
        <ListError key={group.id} message={`${group.name}: ${group.error}`} />
      ))}
      {!providerHasKey(providers, choice.provider) && (
        <div class="text-[12px] text-warning" data-testid="chat-no-provider-key">
          {needsNoKey(providers, choice.provider) ? "Turn on" : "Add the"} {providerName(providers, choice.provider)}{needsNoKey(providers, choice.provider) ? "" : " key"} or choose another model.
        </div>
      )}
    </div>
  );
}
