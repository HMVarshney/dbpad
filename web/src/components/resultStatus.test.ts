import { describe, expect, it } from "vitest";
import { pagingLabel, resultTitle, retrievedLabel } from "./resultStatus";

describe("result status text", () => {
  it("pages as 1-N of N, with + when the cap cut the result", () => {
    expect(pagingLabel(500, true)).toBe("1-500 of 500+");
    expect(pagingLabel(5, false)).toBe("1-5 of 5");
    expect(pagingLabel(0, false)).toBe("0 rows");
  });
  it("uses DataGrip's retrieved sentence with the measured total time only", () => {
    expect(retrievedLabel(500, 123.4)).toBe("500 rows retrieved starting from 1 in 123 ms");
    expect(retrievedLabel(1, 3)).toBe("1 row retrieved starting from 1 in 3 ms");
  });
  it("titles a result by its statement until the user names it", () => {
    expect(resultTitle("", "select *\n  from orders", 1)).toBe("2: select * from orders");
    expect(resultTitle("", "select id, name from customers", 0)).toBe("1: select id, name from cus…");
    expect(resultTitle("", "", 2)).toBe("3");
    expect(resultTitle("Paid orders", "select 1", 0)).toBe("Paid orders");
  });
});
