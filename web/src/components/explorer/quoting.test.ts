import { describe, expect, it } from "vitest";
import { compactCount, formatAge, highlightMatch } from "./format";
import { isDescribable, isSelectable, qualifiedName, selectAllSql } from "./quoting";

describe("quoting", () => {
  it("quotes Postgres identifiers by doubling double quotes", () => {
    expect(qualifiedName("postgres", "public", "users")).toBe('"public"."users"');
    expect(selectAllSql("postgres", "my schema", 'we"ird')).toBe('SELECT * FROM "my schema"."we""ird"');
  });

  it("escapes backticks and backslashes for ClickHouse", () => {
    expect(qualifiedName("clickhouse", "db", "t")).toBe("`db`.`t`");
    expect(selectAllSql("clickhouse", "d`b", "we`ird")).toBe("SELECT * FROM `d\\`b`.`we\\`ird`");
    expect(qualifiedName("clickhouse", "db", "back\\slash")).toBe("`db`.`back\\\\slash`");
  });

  it("omits the qualifier when there is none", () => {
    expect(qualifiedName("clickhouse", "", "fn")).toBe("`fn`");
  });

  it("knows which kinds can be selected and described", () => {
    expect(isSelectable("view")).toBe(true);
    expect(isSelectable("function")).toBe(false);
    expect(isDescribable("table")).toBe(true);
    expect(isDescribable("procedure")).toBe(false);
    expect(isDescribable("type")).toBe(false);
  });
});

describe("format", () => {
  const now = Date.parse("2026-12-19T12:00:00Z");
  it("formats ages", () => {
    expect(formatAge("2026-12-19T11:59:50Z", now)).toBe("just now");
    expect(formatAge("2026-12-19T11:55:00Z", now)).toBe("5 min ago");
    expect(formatAge("2026-12-19T10:00:00Z", now)).toBe("2 h ago");
    expect(formatAge("2026-12-16T12:00:00Z", now)).toBe("3 d ago");
    expect(formatAge("garbage", now)).toBe("");
  });

  it("compacts counts", () => {
    expect(compactCount(950)).toBe("950");
    expect(compactCount(1200)).toBe("1.2k");
    expect(compactCount(48_000)).toBe("48k");
    expect(compactCount(3_400_000)).toBe("3.4M");
  });

  it("highlights the name part of a query", () => {
    expect(highlightMatch("user_events", "EVENT")).toEqual({ before: "user_", match: "event", after: "s" });
    expect(highlightMatch("user_events", "analytics.event")).toEqual({ before: "user_", match: "event", after: "s" });
    expect(highlightMatch("orders", "zzz")).toEqual({ before: "orders", match: "", after: "" });
  });
});
