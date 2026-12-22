import { describe, expect, it } from "vitest";
import {
  cellValueLiteral, clickHouseCompositeLiteral, isNumericColumnType, stringLiteral, valueTextLiteral,
} from "./sqlLiterals";

/** Values that have broken naive quoting before. */
const HOSTILE_TEXTS = [
  "plain", "it's", "''", "'", "back\\slash", "\\'", "\\\\", "\\", "line\nbreak", "carriage\rreturn", "tab\there", "naïve ünï 日本語 🎉",
  "'); DROP TABLE x; --", "'; DROP TABLE x; --", "\\'); DROP TABLE x; --", "", " ", "%_", "$$", "/* c */", "-- c",
];

/** Reads a rendered literal back the way the server would, to prove it is one literal that decodes to the input. */
function decodePostgresLiteral(literal: string): string {
  const isEscapeForm = literal.startsWith("E'");
  const body = literal.slice(isEscapeForm ? 2 : 1);
  let decoded = "";
  let position = 0;
  for (; position < body.length; position += 1) {
    const character = body[position];
    if (character === "'") {
      if (body[position + 1] === "'") { decoded += "'"; position += 1; continue; }
      break;
    }
    if (isEscapeForm && character === "\\") {
      const escaped = body[position + 1];
      decoded += escaped === "n" ? "\n" : escaped === "r" ? "\r" : escaped;
      position += 1;
      continue;
    }
    decoded += character;
  }
  expect(position).toBe(body.length - 1); // the first unescaped quote is the last character
  return decoded;
}

function decodeClickHouseLiteral(literal: string): string {
  const body = literal.slice(1);
  let decoded = "";
  let position = 0;
  for (; position < body.length; position += 1) {
    const character = body[position];
    if (character === "'") break;
    if (character === "\\") {
      const escaped = body[position + 1];
      decoded += escaped === "n" ? "\n" : escaped === "r" ? "\r" : escaped === "0" ? "\0" : escaped;
      position += 1;
      continue;
    }
    decoded += character;
  }
  expect(position).toBe(body.length - 1);
  return decoded;
}

describe("stringLiteral, Postgres", () => {
  it("doubles single quotes and leaves backslashes alone", () => {
    expect(stringLiteral("it's", "postgres")).toBe("'it''s'");
    expect(stringLiteral("back\\slash", "postgres")).toBe("'back\\slash'");
    expect(stringLiteral("\\'", "postgres")).toBe("'\\'''");
    expect(stringLiteral("", "postgres")).toBe("''");
    expect(stringLiteral("''", "postgres")).toBe("''''''");
  });
  it("neutralizes an injection attempt", () => {
    expect(stringLiteral("'); DROP TABLE x; --", "postgres")).toBe("'''); DROP TABLE x; --'");
  });
  it("keeps unicode as it is", () => {
    expect(stringLiteral("naïve 日本語 🎉", "postgres")).toBe("'naïve 日本語 🎉'");
  });
  it("writes line breaks as an escape string so the text stays on one line", () => {
    expect(stringLiteral("a\nb", "postgres")).toBe("E'a\\nb'");
    expect(stringLiteral("a\r\nb'c\\d", "postgres")).toBe("E'a\\r\\nb''c\\\\d'");
  });
  it.each(HOSTILE_TEXTS)("round-trips %j as exactly one literal", (text) => {
    const literal = stringLiteral(text, "postgres");
    expect(literal).not.toMatch(/[\n\r]/);
    expect(decodePostgresLiteral(literal)).toBe(text);
  });
});

describe("stringLiteral, ClickHouse", () => {
  it("escapes backslash and quote", () => {
    expect(stringLiteral("it's", "clickhouse")).toBe("'it\\'s'");
    expect(stringLiteral("back\\slash", "clickhouse")).toBe("'back\\\\slash'");
    expect(stringLiteral("\\'", "clickhouse")).toBe("'\\\\\\''");
    expect(stringLiteral("", "clickhouse")).toBe("''");
  });
  it("neutralizes an injection attempt, also with a leading backslash", () => {
    expect(stringLiteral("'); DROP TABLE x; --", "clickhouse")).toBe("'\\'); DROP TABLE x; --'");
    expect(stringLiteral("\\'); DROP TABLE x; --", "clickhouse")).toBe("'\\\\\\'); DROP TABLE x; --'");
  });
  it("escapes line breaks and NUL", () => {
    expect(stringLiteral("a\nb\rc\0", "clickhouse")).toBe("'a\\nb\\rc\\0'");
  });
  it.each(HOSTILE_TEXTS)("round-trips %j as exactly one literal", (text) => {
    const literal = stringLiteral(text, "clickhouse");
    expect(literal).not.toMatch(/[\n\r]/);
    expect(decodeClickHouseLiteral(literal)).toBe(text);
  });
});

describe("isNumericColumnType", () => {
  it.each(["int2", "int4", "int8", "smallint", "integer", "bigint", "numeric", "numeric(10,2)", "decimal", "float4", "float8", "real", "double precision", "oid"])(
    "Postgres %s is numeric", (columnType) => expect(isNumericColumnType(columnType, "postgres")).toBe(true),
  );
  it.each(["text", "varchar", "uuid", "jsonb", "timestamptz", "bool", "bytea", "int4[]", "money", "interval", ""])(
    "Postgres %j is not numeric", (columnType) => expect(isNumericColumnType(columnType, "postgres")).toBe(false),
  );
  it.each(["UInt8", "Int64", "UInt256", "Float64", "Decimal(18, 4)", "Decimal64(4)", "Nullable(UInt64)", "LowCardinality(Nullable(Int32))"])(
    "ClickHouse %s is numeric", (columnType) => expect(isNumericColumnType(columnType, "clickhouse")).toBe(true),
  );
  it.each(["String", "DateTime", "Date", "UUID", "Array(UInt8)", "Map(String, UInt64)", "Nullable(String)", "Bool", "Enum8('a' = 1)"])(
    "ClickHouse %s is not numeric", (columnType) => expect(isNumericColumnType(columnType, "clickhouse")).toBe(false),
  );
});

describe("valueTextLiteral numbers", () => {
  it.each(["0", "5", "-5", "3.14", "-0.5", "1e5", "1E-7", "2.5e+10", "123456789012345678901234567890", "9007199254740993", "-9007199254740993"])(
    "%s is bare for a numeric column", (numberText) => {
      expect(valueTextLiteral(numberText, "int8", "postgres")).toBe(numberText);
      expect(valueTextLiteral(numberText, "Int64", "clickhouse")).toBe(numberText);
    },
  );
  it.each(["NaN", "nan", "Infinity", "-Infinity", "inf", "0x10", "1_000", "+5", "007", "5.", ".5", "1e", "1 ", " 1", "1,5", "--1", "1;--", "1 OR 1=1", "", "-", "1e5e5", "１２"])(
    "%j is quoted even for a numeric column", (notANumber) => {
      expect(valueTextLiteral(notANumber, "numeric", "postgres")).toBe(stringLiteral(notANumber, "postgres"));
      expect(valueTextLiteral(notANumber, "Float64", "clickhouse")).toBe(stringLiteral(notANumber, "clickhouse"));
    },
  );
  it("quotes a number for a column that is not numeric", () => {
    expect(valueTextLiteral("5", "text", "postgres")).toBe("'5'");
    expect(valueTextLiteral("5", "String", "clickhouse")).toBe("'5'");
    expect(valueTextLiteral("5", "", "postgres")).toBe("'5'");
    expect(valueTextLiteral("5", "uuid", "postgres")).toBe("'5'");
  });
});

describe("valueTextLiteral other types", () => {
  it("writes true/false bare only for boolean columns", () => {
    expect(valueTextLiteral("true", "bool", "postgres")).toBe("true");
    expect(valueTextLiteral("false", "boolean", "postgres")).toBe("false");
    expect(valueTextLiteral("t", "bool", "postgres")).toBe("'t'");
    expect(valueTextLiteral("true", "Bool", "clickhouse")).toBe("true");
    expect(valueTextLiteral("true", "text", "postgres")).toBe("'true'");
  });
  it("quotes json, uuid, timestamps, intervals and the like for the server to cast", () => {
    expect(valueTextLiteral('{"a": "it\'s"}', "jsonb", "postgres")).toBe(`'{"a": "it''s"}'`);
    expect(valueTextLiteral("6f9619ff-8b86-d011-b42d-00cf4fc964ff", "uuid", "postgres")).toBe("'6f9619ff-8b86-d011-b42d-00cf4fc964ff'");
    expect(valueTextLiteral("2026-12-19 14:47:57.123000+05:30", "timestamptz", "postgres")).toBe("'2026-12-19 14:47:57.123000+05:30'");
    expect(valueTextLiteral("2026-12-19", "Date", "clickhouse")).toBe("'2026-12-19'");
  });
  it("quotes a bytea hex display value as the bytea input format", () => {
    expect(valueTextLiteral("\\xdeadbeef", "bytea", "postgres")).toBe("'\\xdeadbeef'");
  });
  it("quotes the empty string", () => {
    expect(valueTextLiteral("", "text", "postgres")).toBe("''");
    expect(valueTextLiteral("", "String", "clickhouse")).toBe("''");
  });
  it("quotes injection text in every column type", () => {
    for (const columnType of ["text", "int4", "jsonb", "bool"]) {
      expect(valueTextLiteral("1'; DROP TABLE x; --", columnType, "postgres")).toBe("'1''; DROP TABLE x; --'");
    }
    for (const columnType of ["String", "UInt8", "Bool", "Nullable(String)"]) {
      expect(valueTextLiteral("1'; DROP TABLE x; --", columnType, "clickhouse")).toBe("'1\\'; DROP TABLE x; --'");
    }
  });
});

describe("ClickHouse composite columns", () => {
  it("turns JSON from the grid into inline literals", () => {
    expect(clickHouseCompositeLiteral('{"k":"it\'s","b\\\\":1}', "Map(String, String)")).toBe("{'k':'it\\'s','b\\\\':1}");
    expect(clickHouseCompositeLiteral('["a",1,null]', "Nullable(Array(String))")).toBe("['a',1,NULL]");
    expect(clickHouseCompositeLiteral('[1,"a"]', "Tuple(UInt8, String)")).toBe("(1,'a')");
    expect(clickHouseCompositeLiteral('{"a":["x","y"],"b":{"c":true}}', "Map(String, String)")).toBe("{'a':['x','y'],'b':{'c':true}}");
  });
  it("escapes quotes, backslashes and line breaks inside Map and Array values", () => {
    expect(valueTextLiteral('{"it\'s":"a\\\\b","n":"l1\\nl2"}', "Map(String, String)", "clickhouse")).toBe("{'it\\'s':'a\\\\b','n':'l1\\nl2'}");
    expect(valueTextLiteral('["\'); DROP TABLE x; --","\\\\\'"]', "Array(String)", "clickhouse")).toBe("['\\'); DROP TABLE x; --','\\\\\\'']");
  });
  it("is not applied to other columns, scalars or invalid JSON", () => {
    expect(clickHouseCompositeLiteral("[1,2]", "String")).toBeNull();
    expect(clickHouseCompositeLiteral("[not json", "Array(UInt8)")).toBeNull();
    expect(clickHouseCompositeLiteral("5", "Array(UInt8)")).toBeNull();
    expect(valueTextLiteral("[1,2]", "String", "clickhouse")).toBe("'[1,2]'");
    expect(valueTextLiteral("[not json", "Array(UInt8)", "clickhouse")).toBe("'[not json'");
  });
  it("is Postgres-neutral: JSON stays one quoted string", () => {
    expect(valueTextLiteral('["a"]', "Array(String)", "postgres")).toBe(`'["a"]'`);
  });
});

describe("cellValueLiteral", () => {
  it("writes finite numbers and booleans bare", () => {
    expect(cellValueLiteral(5, "", "postgres")).toBe("5");
    expect(cellValueLiteral(-0.5, "", "postgres")).toBe("-0.5");
    expect(cellValueLiteral(1e21, "", "postgres")).toBe("1e+21");
    expect(cellValueLiteral(true, "", "postgres")).toBe("true");
    expect(cellValueLiteral(false, "", "clickhouse")).toBe("false");
  });
  it("quotes non-finite numbers", () => {
    expect(cellValueLiteral(Number.NaN, "", "postgres")).toBe("'NaN'");
    expect(cellValueLiteral(Number.POSITIVE_INFINITY, "", "clickhouse")).toBe("'Infinity'");
  });
  it("quotes strings, including bigint strings of unknown columns", () => {
    expect(cellValueLiteral("DE", "", "postgres")).toBe("'DE'");
    expect(cellValueLiteral("9007199254740993", "", "postgres")).toBe("'9007199254740993'");
    expect(cellValueLiteral("9007199254740993", "int8", "postgres")).toBe("9007199254740993");
  });
  it("renders objects as quoted JSON text (Postgres)", () => {
    expect(cellValueLiteral({ a: "it's" }, "jsonb", "postgres")).toBe(`'{"a":"it''s"}'`);
  });
  it("renders a ClickHouse Map cell as a Map literal", () => {
    expect(cellValueLiteral({ k: "it's" }, "Map(String, String)", "clickhouse")).toBe("{'k':'it\\'s'}");
  });
  it("renders NULL", () => {
    expect(cellValueLiteral(null, "", "postgres")).toBe("NULL");
  });
});
