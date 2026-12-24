import { describe, expect, it } from "vitest";
import { buildConnectionUrl, parseConnectionUrl } from "./connectionUrl";

describe("parseConnectionUrl", () => {
  it("splits a plain redis URL", () => {
    expect(parseConnectionUrl("redis://cache.redis.example.internal:6379")).toEqual({
      kind: "redis", host: "cache.redis.example.internal", portText: "6379", user: "", password: "", database: "", tls: false,
    });
  });
  it("reads user, password, database index and TLS", () => {
    expect(parseConnectionUrl(" rediss://app:p%40ss@cache.internal:6380/2 ")).toEqual({
      kind: "redis", host: "cache.internal", portText: "6380", user: "app", password: "p@ss", database: "2", tls: true,
    });
  });
  it("reads postgres URLs with sslmode", () => {
    expect(parseConnectionUrl("postgresql://reader@db.internal/app?sslmode=require")).toEqual({
      kind: "postgres", host: "db.internal", portText: "", user: "reader", password: "", database: "app", tls: true,
    });
  });
  it("ignores plain host names and unknown schemes", () => {
    expect(parseConnectionUrl("cache.redis.example.internal")).toBeUndefined();
    expect(parseConnectionUrl("http://example.com")).toBeUndefined();
  });
});

describe("buildConnectionUrl", () => {
  const base = { kind: "postgres" as const, host: "db.example.internal", port: 5432, database: "app", user: "me", tls: true };
  it("survives being pasted back, whatever the password holds", () => {
    const password = "p@ss:w/rd?#%'(é";
    expect(parseConnectionUrl(buildConnectionUrl(base, password))).toEqual({
      kind: "postgres", host: base.host, portText: "5432", user: "me", password, database: "app", tls: true,
    });
    expect(parseConnectionUrl(buildConnectionUrl({ ...base, kind: "redis", host: "::1", port: 6379, user: "", database: "2" }, password))).toEqual({
      kind: "redis", host: "::1", portText: "6379", user: "", password, database: "2", tls: true,
    });
  });
  it("leaves out what is not set", () => {
    expect(buildConnectionUrl({ ...base, port: 0, tls: false })).toBe("postgres://me@db.example.internal/app");
  });
  it("reads its own ClickHouse URLs back", () => {
    for (const [port, protocol] of [[8443, "http"], [9440, "native"]] as const) {
      expect(parseConnectionUrl(buildConnectionUrl({ ...base, kind: "clickhouse", port, protocol }, "p@ss"))).toEqual({
        kind: "clickhouse", host: base.host, portText: String(port), user: "me", password: "p@ss", database: "app", tls: true, protocol,
      });
    }
  });
  it("names ClickHouse by its protocol", () => {
    expect(buildConnectionUrl({ ...base, kind: "clickhouse", port: 8443, protocol: "http" })).toBe("https://me@db.example.internal:8443/app");
    expect(buildConnectionUrl({ ...base, kind: "clickhouse", port: 9440, protocol: "native" })).toBe("clickhouse://me@db.example.internal:9440/app?secure=true");
  });
});
