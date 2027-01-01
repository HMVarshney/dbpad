/** Pure helpers of the saved chats list and the model selector. */
import type {
  ChatModel, ChatModelChoice, ChatProviderModels, ChatProviderStatus, ChatStatus, ChatSummary,
} from "../types";

export function providerHasKey(providers: readonly ChatProviderStatus[], providerId: string): boolean {
  return providers.some((provider) => provider.id === providerId && provider.hasKey);
}

/** True for Claude Code, which has its own login; an unknown provider counts as one with a key. */
export function needsNoKey(providers: readonly ChatProviderStatus[], providerId: string): boolean {
  return providers.some((provider) => provider.id === providerId && !provider.usesKey);
}

export function providerName(providers: readonly ChatProviderStatus[], providerId: string): string {
  return providers.find((provider) => provider.id === providerId)?.name ?? providerId;
}

/** A new chat starts with the model of the chat used last whose provider still has a key, else the server's default. */
export function defaultChoice(chats: readonly ChatSummary[], status: ChatStatus | undefined): ChatModelChoice {
  const lastUsable = chats.find((chat) => chat.model && providerHasKey(status?.providers ?? [], chat.provider));
  const source = lastUsable ?? status;
  return { provider: source?.provider ?? "", model: source?.model ?? "" };
}

/**
 * The selector's groups, one per provider. The selected model is always among them, by its id if no list has it
 * (the provider lost its key, its list failed, or the model is gone).
 */
export function modelGroups(
  providerModels: readonly ChatProviderModels[], providers: readonly ChatProviderStatus[], selected: ChatModelChoice,
): { id: string; name: string; models: ChatModel[] }[] {
  const groups = providerModels.map((group) => ({ id: group.id, name: group.name, models: [...group.models] }));
  if (selected.model) {
    let selectedGroup = groups.find((group) => group.id === selected.provider);
    if (!selectedGroup) {
      selectedGroup = { id: selected.provider, name: providerName(providers, selected.provider), models: [] };
      groups.push(selectedGroup);
    }
    if (!selectedGroup.models.some((model) => model.id === selected.model)) {
      selectedGroup.models.unshift({ id: selected.model, displayName: selected.model });
    }
  }
  return groups.filter((group) => group.models.length > 0);
}

/** An option value naming provider and model; both are opaque, so no separator is safe. */
export function choiceValue(choice: ChatModelChoice): string {
  return JSON.stringify([choice.provider, choice.model]);
}

export function choiceOfValue(value: string): ChatModelChoice {
  const [provider, model] = JSON.parse(value) as [string, string];
  return { provider, model };
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

function startOfDay(time: Date): number {
  return new Date(time.getFullYear(), time.getMonth(), time.getDate()).getTime();
}

export function relativeDate(updatedAt: string, now: Date): string {
  const updated = new Date(updatedAt);
  if (Number.isNaN(updated.getTime())) return "";
  const elapsed = now.getTime() - updated.getTime();
  if (elapsed < MINUTE) return "just now";
  if (elapsed < HOUR) return `${Math.floor(elapsed / MINUTE)} min ago`;
  // calendar days, rounded because of daylight saving
  const days = Math.round((startOfDay(now) - startOfDay(updated)) / (24 * HOUR));
  if (days === 0) return `${Math.floor(elapsed / HOUR)} h ago`;
  if (days === 1) return "yesterday";
  if (days < 7) return `${days} days ago`;
  return updated.toLocaleDateString();
}
