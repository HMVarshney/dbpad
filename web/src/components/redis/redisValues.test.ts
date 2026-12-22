import { describe, expect, it } from "vitest";
import {
  formatBytes, formatTtlCompact, formatTtlLong, hexDump, isServerHexValue, lengthLabel, parseTtlInput, prettyJsonOf,
} from "./redisValues";

describe("TTL formatting", () => {
  it("shows one unit in the tree", () => {
    expect(formatTtlCompact(45_000)).toBe("45s");
    expect(formatTtlCompact(23 * 60_000 + 59_000)).toBe("23m");
    expect(formatTtlCompact(5 * 3_600_000 + 1)).toBe("5h");
    expect(formatTtlCompact(3 * 86_400_000)).toBe("3d");
    expect(formatTtlCompact(-1)).toBe("");
    expect(formatTtlCompact(-2)).toBe("");
    expect(formatTtlCompact(400)).toBe("400ms");
  });
  it("shows two units in the key header", () => {
    expect(formatTtlLong(-1)).toBe("no expiry");
    expect(formatTtlLong(-2)).toBe("gone");
    expect(formatTtlLong(23 * 60_000 + 4000)).toBe("23m 4s");
    expect(formatTtlLong(3_900_000)).toBe("1h 5m");
    expect(formatTtlLong(2 * 86_400_000 + 3 * 3_600_000)).toBe("2d 3h");
    expect(formatTtlLong(60_000)).toBe("1m");
  });
});

describe("parseTtlInput", () => {
  it("reads seconds and units", () => {
    expect(parseTtlInput("90")).toEqual({ op: "expire", ttlMs: 90_000 });
    expect(parseTtlInput("5m")).toEqual({ op: "expire", ttlMs: 300_000 });
    expect(parseTtlInput(" 2H ")).toEqual({ op: "expire", ttlMs: 7_200_000 });
    expect(parseTtlInput("1d")).toEqual({ op: "expire", ttlMs: 86_400_000 });
    expect(parseTtlInput("1.5s")).toEqual({ op: "expire", ttlMs: 1500 });
  });
  it("reads no expiry", () => {
    for (const text of ["", "no expiry", "None", "persist", "-1"]) expect(parseTtlInput(text)).toEqual({ op: "persist" });
  });
  it("rejects nonsense and zero", () => {
    expect(parseTtlInput("soon")).toHaveProperty("error");
    expect(parseTtlInput("0")).toHaveProperty("error");
    expect(parseTtlInput("-5")).toHaveProperty("error");
  });
});

describe("display helpers", () => {
  it("formats sizes", () => {
    expect(formatBytes(340)).toBe("340 B");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(1_258_291)).toBe("1.2 MiB");
  });
  it("names the length by type", () => {
    expect(lengthLabel("hash", 1204)).toBe("1,204 fields");
    expect(lengthLabel("string", 5)).toBe("5 bytes");
    expect(lengthLabel("ReJSON-RL", 5)).toBe("5");
  });
  it("detects server hex values", () => {
    expect(isServerHexValue("\\x00ff")).toBe(true);
    expect(isServerHexValue("\\xzz")).toBe(false);
    expect(isServerHexValue("plain")).toBe(false);
    expect(isServerHexValue("")).toBe(false);
  });
  it("dumps hex", () => {
    expect(hexDump("Hi\n")).toBe(`00000000  48 69 0a${" ".repeat(47 - 8)}  Hi.`);
    expect(hexDump("\\x4869")).toContain("48 69");
  });
  it("pretty prints JSON objects and arrays only", () => {
    expect(prettyJsonOf("{\"a\":1}")).toBe("{\n  \"a\": 1\n}");
    expect(prettyJsonOf("12")).toBeUndefined();
    expect(prettyJsonOf("{oops")).toBeUndefined();
  });
});
