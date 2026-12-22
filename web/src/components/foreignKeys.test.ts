import { describe, expect, it } from "vitest";
import type { CellValue, Column, ForeignKeys, IncomingForeignKey, OutgoingForeignKey } from "../types";
import { buildTableQuery } from "./tableQuery";
import {
  describeIncomingForeignKey, incomingJump, outgoingJump, outgoingKeysOfColumn,
} from "./foreignKeys";

const TABLE_OID = 100;
const columns: Column[] = [
  { name: "id", type: "int4", sourceTableOid: TABLE_OID, sourceColumnNumber: 1 },
  { name: "country", type: "text", sourceTableOid: TABLE_OID, sourceColumnNumber: 2 },
  { name: "region_id", type: "int4", sourceTableOid: TABLE_OID, sourceColumnNumber: 3 },
  { name: "computed", type: "text" },
];
const multiColumnKey: OutgoingForeignKey = {
  constraintName: "city_region_fkey",
  columns: [{ name: "country", number: 2 }, { name: "region_id", number: 3 }],
  target: { schema: "geo", table: "region", oid: 200, columns: ["country_code", "id"] },
};

describe("outgoingJump", () => {
  it("filters every key column of a multi-column key from the same row", () => {
    const row: CellValue[] = [1, "DE", 7, null];
    const result = outgoingJump(multiColumnKey, columns, row, TABLE_OID);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.jump.schema).toBe("geo");
    expect(result.jump.table).toBe("region");
    expect(result.jump.where).toBe(`"country_code" = 'DE' AND "id" = 7`);
    expect(buildTableQuery({ schema: result.jump.schema, name: result.jump.table, where: result.jump.where, orderBy: "" }, "postgres"))
      .toBe(`SELECT * FROM "geo"."region"\nWHERE "country_code" = 'DE' AND "id" = 7`);
  });

  it("names the target columns, so no column indexes are needed", () => {
    const result = outgoingJump(multiColumnKey, columns, [1, "DE", 7, null], TABLE_OID);
    if (!result.ok) throw new Error("expected a jump");
    expect(result.jump).toEqual({ schema: "geo", table: "region", where: `"country_code" = 'DE' AND "id" = 7` });
  });

  it("is disabled when a key column is not in the result", () => {
    const result = outgoingJump(multiColumnKey, columns.filter((column) => column.name !== "region_id"), [1, "DE", null], TABLE_OID);
    expect(result).toEqual({ ok: false, reason: 'Column "region_id" is not in this result, so the key cannot be followed.' });
  });

  it("is disabled when any key value is NULL", () => {
    const result = outgoingJump(multiColumnKey, columns, [1, "DE", null, null], TABLE_OID);
    expect(result).toEqual({ ok: false, reason: '"region_id" is NULL in this row.' });
  });

  it("ignores columns of other tables with the same attnum", () => {
    const joined: Column[] = [{ name: "x", type: "int4", sourceTableOid: 999, sourceColumnNumber: 2 }, ...columns];
    const result = outgoingJump(multiColumnKey, joined, ["wrong", 1, "DE", 7, null], TABLE_OID);
    if (!result.ok) throw new Error("expected a jump");
    expect(result.jump.where).toBe(`"country_code" = 'DE' AND "id" = 7`);
  });

  it("quotes strings, writes numbers and booleans bare and escapes quotes", () => {
    const keyOnText: OutgoingForeignKey = {
      constraintName: "k", columns: [{ name: "country", number: 2 }], target: { schema: "s", table: "t", oid: 1, columns: ['we"ird'] },
    };
    const whereFor = (cellValue: CellValue) => {
      const result = outgoingJump(keyOnText, columns, [1, cellValue, 7, null], TABLE_OID);
      if (!result.ok) throw new Error("expected a jump");
      return result.jump.where;
    };
    expect(whereFor("O'Brien")).toBe(`"we""ird" = 'O''Brien'`);
    expect(whereFor("'); DROP TABLE x; --")).toBe(`"we""ird" = '''); DROP TABLE x; --'`);
    expect(whereFor("back\\slash")).toBe(`"we""ird" = 'back\\slash'`);
    expect(whereFor("")).toBe(`"we""ird" = ''`);
    expect(whereFor(42)).toBe(`"we""ird" = 42`);
    expect(whereFor(-1.5)).toBe(`"we""ird" = -1.5`);
    expect(whereFor(true)).toBe(`"we""ird" = true`);
    expect(whereFor("9007199254740993")).toBe(`"we""ird" = '9007199254740993'`);
    expect(whereFor("line\nbreak")).toBe(`"we""ird" = E'line\\nbreak'`);
  });


  it("renders non-scalar values as their JSON text", () => {
    const keyOnJson: OutgoingForeignKey = {
      constraintName: "k", columns: [{ name: "id", number: 1 }], target: { schema: "s", table: "t", oid: 1, columns: ["payload"] },
    };
    const result = outgoingJump(keyOnJson, columns, [{ a: 1 }, "x", 1, null], TABLE_OID);
    if (!result.ok) throw new Error("expected a jump");
    expect(result.jump.where).toBe(`"payload" = '{"a":1}'`);
  });
});

describe("incomingJump", () => {
  const incomingKey: IncomingForeignKey = {
    constraintName: "city_region_fkey",
    source: { schema: "geo", table: "city", oid: 300, columns: ["country", "region_id"] },
    columns: [{ name: "country", number: 2 }, { name: "region_id", number: 3 }],
  };
  it("filters the referencing columns with this row's referenced values", () => {
    const result = incomingJump(incomingKey, columns, [1, "DE", 7, null], TABLE_OID);
    if (!result.ok) throw new Error("expected a jump");
    expect(result.jump.table).toBe("city");
    expect(result.jump.where).toBe(`"country" = 'DE' AND "region_id" = 7`);
  });
  it("is disabled when a referenced column is missing or NULL", () => {
    expect(incomingJump(incomingKey, columns.slice(0, 2), [1, "DE"], TABLE_OID).ok).toBe(false);
    expect(incomingJump(incomingKey, columns, [1, null, 7, null], TABLE_OID).ok).toBe(false);
  });
  it("is named schema.table.columns", () => {
    expect(describeIncomingForeignKey(incomingKey)).toBe("geo.city.(country, region_id)");
    expect(describeIncomingForeignKey({ ...incomingKey, source: { ...incomingKey.source, columns: ["parent_id"] } })).toBe("geo.city.parent_id");
  });
});

describe("outgoingKeysOfColumn", () => {
  const foreignKeys: ForeignKeys = { outgoing: [multiColumnKey], incoming: [] };
  it("finds the keys that include the column", () => {
    expect(outgoingKeysOfColumn(foreignKeys, columns[2])).toEqual([multiColumnKey]);
    expect(outgoingKeysOfColumn(foreignKeys, columns[0])).toEqual([]);
    expect(outgoingKeysOfColumn(foreignKeys, columns[3])).toEqual([]);
    expect(outgoingKeysOfColumn(undefined, columns[2])).toEqual([]);
  });
});
