import { describe, expect, it } from "vitest";
import { keptMentions, mentionAtCaret, mentionedTable, mentionOfMatches, mentionText, partialNames, rankByName, withPicked, type MentionedTable } from "./chatMentions";

const table = (name: string, profileId = "ch", database = "shop"): MentionedTable => ({ profileId, database, schema: "", name });

describe("# mentions", () => {
  it("finds the one being typed at the caret", () => {
    expect(mentionAtCaret("rows in #ord", 12)).toEqual({ start: 8, query: "ord" });
    expect(mentionAtCaret("#", 1)).toEqual({ start: 0, query: "" });
    expect(mentionAtCaret("(#shop.ord) x", 10)).toEqual({ start: 1, query: "shop.ord" });
    expect(mentionAtCaret("rows in #ord today", 18)).toBeUndefined();
    expect(mentionAtCaret("a#b", 3)).toBeUndefined();
    expect(mentionAtCaret("rows in #orders", 11)).toEqual({ start: 8, query: "or" });
  });

  it("writes a table with its schema or database", () => {
    const hit = { database: "", schema: "public", kind: "table" as const, name: "orders" };
    expect(mentionText("postgres", hit)).toBe("#public.orders");
    expect(mentionedTable("pg", "postgres", "app", hit)).toEqual({ profileId: "pg", database: "app", schema: "public", name: "orders" });
    const clickHouseHit = { database: "shop", schema: "shop", kind: "table" as const, name: "12_orders" };
    expect(mentionText("clickhouse", clickHouseHit)).toBe("#shop.12_orders");
    expect(mentionedTable("ch", "clickhouse", "", clickHouseHit)).toEqual(table("12_orders"));
  });

  it("keeps a picked table only while its whole text is there", () => {
    const picked = withPicked("#or", [], "#shop.orders", table("orders"));
    expect(keptMentions("sum #shop.orders, by day", picked)).toEqual(picked);
    expect(keptMentions("sum #shop.orders.", picked)).toEqual(picked);
    expect(keptMentions("sum #shop.orders_old", picked)).toEqual([]);
    expect(keptMentions("sum", picked)).toEqual([]);
  });

  it("keeps both tables when one text was picked on two connections", () => {
    const first = withPicked("#or", [], "#shop.orders", table("orders"));
    const both = withPicked("#shop.orders vs #or", first, "#shop.orders", table("orders", "other"));
    expect(both).toHaveLength(1);
    expect(both[0].tables.map((candidate) => candidate.profileId)).toEqual(["ch", "other"]);
    expect(withPicked("#or", first, "#shop.orders", table("orders", "other"))[0].tables).toHaveLength(1);
  });

  it("lists names typed in part, not picked ones, numbers or anchors", () => {
    const picked = withPicked("", [], "#shop.orders", table("orders"));
    expect(partialNames("join #shop.orders with #cust, #shop.orders_old and #1694_city. #cust", picked)).toEqual(["cust", "shop.orders_old", "1694_city"]);
    expect(partialNames("issue #42, a#b, https://example.com/#top, # title, #x", [])).toEqual([]);
    const odd = withPicked("", [], "#shop.my table", table("my table"));
    expect(partialNames("rows in #shop.my table", odd)).toEqual([]);
  });

  it("puts the best names first, whichever connection they are on", () => {
    const names = ["my_orders", "orders_old", "orders_by_day", "orders"];
    expect(rankByName(names, "orders", (name) => name)).toEqual(["orders", "orders_old", "orders_by_day", "my_orders"]);
    expect(rankByName(names, "shop.ORDERS", (name) => name)[0]).toBe("orders");
  });

  it("prefers the exact name, and says when matches are left out", () => {
    const many = Array.from({ length: 14 }, (_, index) => table(`orders_${index}`));
    expect(mentionOfMatches("orders", many, false)).toMatchObject({ text: "#orders", more: true });
    expect(mentionOfMatches("orders", many, false).tables).toHaveLength(10);
    expect(mentionOfMatches("ORDERS", [table("orders"), ...many], true)).toEqual({ text: "#ORDERS", tables: [table("orders")], more: false });
    expect(mentionOfMatches("shop.orders", [table("orders"), table("orders_1")], false).tables).toEqual([table("orders")]);
    expect(mentionOfMatches("zzz", [], false)).toEqual({ text: "#zzz", tables: [], more: false });
  });
});
