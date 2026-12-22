import { describe, expect, it } from "vitest";
import { parseConnectionUrl } from "./connectionUrl";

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
