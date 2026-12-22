import { describe, expect, it } from "vitest";
import { errorsText, modeLabel, outcomeLine, reportText, reportTotals, type ReportEntry } from "./runReport";

const entry = (changes: Partial<ReportEntry>): ReportEntry => ({
  number: 1, status: "done", text: "select 1", start: 0, end: 8, hasResultSet: true, rowsReturned: 0, rowsAffected: 0,
  durationMs: 5, errorMessage: "", resultId: null, ...changes,
});

const entries = [
  entry({ rowsReturned: 3 }),
  entry({ number: 2, text: "update t\nset a = 1", hasResultSet: false, rowsAffected: 7, durationMs: 1.6 }),
  entry({ number: 3, status: "failed", text: "err", errorMessage: "line one\n\tline two" }),
  entry({ number: 4, status: "cancelled", errorMessage: "query cancelled" }),
  entry({ number: 5, status: "notRun", durationMs: null }),
];

describe("run report", () => {
  it("counts outcomes and rows", () => {
    expect(reportTotals(entries)).toEqual({
      total: 5, succeeded: 2, failed: 1, cancelled: 1, notRun: 1, running: 0, queued: 0, rowsReturned: 3, rowsAffected: 7,
    });
  });

  it("says only the outcomes that occurred", () => {
    expect(outcomeLine(reportTotals(entries))).toBe("2 succeeded, 1 failed, 1 cancelled, 1 not run");
    expect(outcomeLine(reportTotals(entries.slice(0, 2)))).toBe("2 succeeded");
  });

  it("writes one tab-separated line per statement", () => {
    expect(reportText(entries).split("\n")).toEqual([
      "#\tstatus\trows\tduration ms\terror\tstatement",
      "1\tsucceeded\t3\t5\t\tselect 1",
      "2\tsucceeded\t7\t2\t\tupdate t",
      "3\tfailed\t\t5\tline one line two\terr",
      "4\tcancelled\t\t5\tquery cancelled\tselect 1",
      "5\tnot run\t\t\t\tselect 1",
    ]);
  });

  it("copies failed statements with their whole message", () => {
    expect(errorsText(entries)).toBe("#3 err\nline one\n\tline two");
  });

  it("describes the mode", () => {
    expect(modeLabel({ parallelLimit: null, onFailure: "stop" })).toBe("One at a time · on failure: stop");
    expect(modeLabel({ parallelLimit: 4, onFailure: "skip" })).toBe("Parallel ×4 · on failure: skip and continue");
  });
});
