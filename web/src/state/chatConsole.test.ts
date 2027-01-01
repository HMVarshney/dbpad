import { describe, expect, it } from "vitest";
import type { Profile } from "../types";
import { aiConnections, chooseConsoleTarget } from "./chatConsole";
import type { AssistantPart, ChatToolCall } from "./chatTranscript";

const profile = (id: string, name: string, changes: Partial<Profile> = {}): Profile => ({
  id, name, kind: "postgres", host: "example", port: 5432, database: "app", user: "reader", tls: false,
  readOnly: false, prod: false, origin: "personal", hasPassword: false, aiAccess: true, hasReadOnlyPassword: false, ...changes,
});
const profiles = [profile("orders", "Orders"), profile("events", "Events", { kind: "clickhouse" }), profile("cache", "Cache", { kind: "redis" }), profile("files", "Files", { kind: "s3" })];
const tool = (connection: string, sql = "select 1", database = "main", toolName = "run_query"): AssistantPart => ({
  kind: "tool",
  toolCall: { id: connection, name: toolName, connection, database, sql, production: false, detail: "", status: "finished", error: "", rows: 0, incomplete: "", durationMs: 0 } satisfies ChatToolCall,
});
const text: AssistantPart = { kind: "text", text: "answer" };
const onOrders = { profileId: "orders", database: "reporting" };

describe("console connection of an SQL block", () => {
  it("takes the last SQL tool call before the block", () => {
    const parts = [tool("Orders"), tool("Events", "select 2", "default"), tool("Orders", ""), text, tool("Orders")];
    expect(chooseConsoleTarget({ parts, partIndex: 3, profiles, activeTab: onOrders })).toEqual({ profileId: "events", database: "default" });
  });

  it("opens SQL over S3 files in the S3 connection, and never in Redis", () => {
    expect(chooseConsoleTarget({ parts: [tool("Files", "select 1", ""), text], partIndex: 1, profiles, activeTab: onOrders }))
      .toEqual({ profileId: "files", database: "" });
    const listKeys = tool("Cache", "", "", "list_keys");
    expect(chooseConsoleTarget({ parts: [listKeys, text], partIndex: 1, profiles, activeTab: onOrders })).toEqual(onOrders);
    const describeFile = tool("Files", "", "", "describe_file");
    expect(chooseConsoleTarget({ parts: [describeFile, text], partIndex: 1, profiles, activeTab: onOrders }))
      .toEqual({ profileId: "files", database: "" });
    expect(chooseConsoleTarget({ parts: [text], partIndex: 0, profiles, activeTab: { profileId: "files", database: "" } }))
      .toEqual({ profileId: "files", database: "" });
    expect(aiConnections(profiles).map((connection) => connection.name)).toEqual(["Orders", "Events", "Cache", "Files"]);
  });

  it("keeps the named connection after its AI access was turned off", () => {
    const withoutAccess = [profile("orders", "Orders"), profile("events", "Events", { aiAccess: false })];
    const parts = [tool("Events", "select 1", "default"), text];
    expect(chooseConsoleTarget({ parts, partIndex: 1, profiles: withoutAccess, activeTab: onOrders })).toEqual({ profileId: "events", database: "default" });
  });

  it("falls back to the active tab without a usable tool call", () => {
    expect(chooseConsoleTarget({ parts: [text], partIndex: 0, profiles, activeTab: onOrders })).toEqual(onOrders);
    expect(chooseConsoleTarget({ parts: [tool("Gone"), text], partIndex: 1, profiles, activeTab: onOrders })).toEqual(onOrders);
    const twins = [...profiles, profile("events-2", "Events")];
    expect(chooseConsoleTarget({ parts: [tool("Events"), text], partIndex: 1, profiles: twins, activeTab: onOrders })).toEqual(onOrders);
  });

  it("leaves the choice to the user without a tab, or on a Redis tab", () => {
    expect(chooseConsoleTarget({ parts: [text], partIndex: 0, profiles, activeTab: undefined })).toBeUndefined();
    expect(chooseConsoleTarget({ parts: [text], partIndex: 0, profiles, activeTab: { profileId: "cache", database: "0" } })).toBeUndefined();
  });
});
