import { describe, expect, it } from "vitest";
import { choiceOfValue, choiceValue, defaultChoice, modelGroups, relativeDate } from "./chatList";

describe("chat list helpers", () => {
  const now = new Date(2027, 0, 10, 15, 0);
  const at = (...parts: [number, number, number, number?, number?]) => new Date(...parts).toISOString();

  it("words how long ago a chat was used", () => {
    expect(relativeDate(at(2027, 0, 10, 14, 59), now)).toBe("1 min ago");
    expect(relativeDate(at(2027, 0, 10, 12, 0), now)).toBe("3 h ago");
    expect(relativeDate(at(2027, 0, 9, 23, 0), now)).toBe("yesterday");
    expect(relativeDate(at(2027, 0, 6, 1, 0), now)).toBe("4 days ago");
    expect(relativeDate(at(2026, 10, 1), now)).toBe(new Date(2026, 10, 1).toLocaleDateString());
    expect(relativeDate("nonsense", now)).toBe("");
  });

});

const providers = [{ id: "anthropic", name: "Anthropic", hasKey: false, usesKey: true }, { id: "openai", name: "OpenAI", hasKey: true, usesKey: true }];
const status = { providers, provider: "openai", model: "server-model" };
const summary = (provider: string, model: string) => ({ id: model, title: "", provider, model, updatedAt: "", running: false });

describe("model choice", () => {
  const providerModels = [{ id: "openai", name: "OpenAI", models: [{ id: "a", displayName: "A" }], error: "" }];
  const shown = (selected: { provider: string; model: string }) => modelGroups(providerModels, providers, selected)
    .map((group) => [group.name, ...group.models.map((model) => model.displayName)]);

  it("keeps a selected model that no list has, in its provider's group", () => {
    expect(shown({ provider: "openai", model: "a" })).toEqual([["OpenAI", "A"]]);
    expect(shown({ provider: "openai", model: "gone" })).toEqual([["OpenAI", "gone", "A"]]);
    expect(shown({ provider: "anthropic", model: "old" })).toEqual([["OpenAI", "A"], ["Anthropic", "old"]]);
  });

  it("names provider and model in one option value", () => {
    const choice = { provider: "open:ai", model: 'm:1 "x"' };
    expect(choiceOfValue(choiceValue(choice))).toEqual(choice);
  });

  it("starts a new chat with the last chat whose provider has a key, else the server's default", () => {
    expect(defaultChoice([summary("anthropic", "x"), summary("openai", "y")], status)).toEqual({ provider: "openai", model: "y" });
    expect(defaultChoice([summary("anthropic", "x")], status)).toEqual({ provider: "openai", model: "server-model" });
    expect(defaultChoice([], undefined)).toEqual({ provider: "", model: "" });
  });
});
