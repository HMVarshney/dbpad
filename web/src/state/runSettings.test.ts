import { describe, expect, it } from "vitest";
import { DEFAULT_RUN_SETTINGS, parseRunSettings } from "./runSettings";

describe("parseRunSettings", () => {
  it("defaults to today's Run all behaviour", () => {
    expect(parseRunSettings(null)).toEqual({ execution: "sequential", parallelLimit: 4, onFailure: "stop", showReport: true });
  });

  it.each(["not json", "null", "5", "[]", "{}"])("falls back to the defaults for %s", (rawText) => {
    expect(parseRunSettings(rawText)).toEqual(DEFAULT_RUN_SETTINGS);
  });

  it("keeps valid values", () => {
    const settings = { execution: "parallel", parallelLimit: 8, onFailure: "skip", showReport: false };
    expect(parseRunSettings(JSON.stringify(settings))).toEqual(settings);
  });

  it.each([1, 9, 2.5, "4", -3])("rejects the parallel limit %s without losing the other fields", (parallelLimit) => {
    expect(parseRunSettings(JSON.stringify({ execution: "parallel", parallelLimit, onFailure: "explode" })))
      .toEqual({ ...DEFAULT_RUN_SETTINGS, execution: "parallel" });
  });
});
