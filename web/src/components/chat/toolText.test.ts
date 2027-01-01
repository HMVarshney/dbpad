import { describe, expect, it } from "vitest";
import { outcomeOf, toolLabel } from "./toolText";

const call = (name: string, rows: number, error = "") => ({ name, rows, error, durationMs: 5 });

describe("tool call wording", () => {
  it("names the file and key tools", () => {
    expect(["list_files", "describe_file", "read_file", "list_keys", "read_key", "search_history", "new_tool"].map(toolLabel))
      .toEqual(["List files", "Describe file", "Read file", "List keys", "Read key", "Search history", "new_tool"]);
  });

  it("counts what each tool returns", () => {
    expect([call("run_query", 2), call("read_key", 1), call("list_keys", 3), call("list_files", 1), call("read_file", 0), call("search_history", 1)].map(outcomeOf))
      .toEqual(["2 rows · 5 ms", "1 row · 5 ms", "3 keys · 5 ms", "1 entry · 5 ms", "5 ms", "1 run · 5 ms"]);
    expect(outcomeOf(call("list_keys", 0, "denied"))).toBe("5 ms");
  });
});
