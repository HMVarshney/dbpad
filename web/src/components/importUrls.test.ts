import { describe, expect, it } from "vitest";
import type { Profile } from "../types";
import { parseImportList } from "./importUrls";

const existing = [{ id: "a", name: "app", kind: "postgres", host: "db.internal", port: 5432, database: "app", user: "me", tls: false, readOnly: false, prod: false }] as unknown as Profile[];
const read = (text: string) => parseImportList(text, existing);

describe("parseImportList", () => {
  it("reads bare URLs and .env lines, skipping blanks and comments", () => {
    const lines = read('# mine\n\nexport ORDERS_DB="postgres://me:p%40ss@orders.internal/orders"\nredis://cache.internal/2\n');
    expect(lines.map((line) => line.label)).toEqual(["ORDERS_DB", "cache.internal/2"]);
    expect(lines[0].submission).toMatchObject({ kind: "postgres", port: 5432, user: "me", password: "p@ss", prod: false, environment: "dev" });
  });
  it("uses the name and environment of a URL copied from TablePlus", () => {
    const [line] = read("postgresql://me:x@db2.internal/app?statusColor=F8F8F8&env=production&name=Main%20DB&tLSMode=2");
    expect(line.submission).toMatchObject({ name: "Main DB", prod: true, readOnly: true, tls: true });
  });
  it("treats a production looking name as production, but not localhost", () => {
    expect(read("PROD_DB=postgres://me@db3.internal/x")[0].submission).toMatchObject({ prod: true, readOnly: true });
    expect(read("PRODUCTS=postgres://me@db3.internal/x")[0].submission).toMatchObject({ prod: false });
    expect(read("prod=postgres://me@localhost/x")[0].submission).toMatchObject({ prod: false, environment: "local" });
  });
  it("skips known connections and repeats, and keeps names unique", () => {
    const lines = read("postgres://me@db.internal/app\napp=postgres://me@other.internal/app\npostgres://me@other.internal:5432/app");
    expect(lines.map((line) => line.problem ?? line.submission?.name)).toEqual(["You already have this connection", "app 2", "You already have this connection"]);
  });
  it("never shows the text of a line it cannot read", () => {
    expect(read("mysql://me:secret@db/x")).toEqual([{ label: "Line 1", problem: "Not a Postgres, ClickHouse, Redis or S3 URL" }]);
  });
});
