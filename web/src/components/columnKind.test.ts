import { describe, expect, it } from "vitest";
import { columnKindOf } from "./columnKind";

const editTarget = { editable: true, keyColumns: ["id"], columnNames: { 0: "id", 1: "user_id" } };

describe("columnKindOf", () => {
  it("primary key wins, then foreign key, else plain", () => {
    expect(columnKindOf(editTarget, 0, 1)).toBe("primary");
    expect(columnKindOf(editTarget, 1, 1)).toBe("foreign");
    expect(columnKindOf(editTarget, 1, 0)).toBe("plain");
    expect(columnKindOf(null, 0, 0)).toBe("plain");
  });
});
