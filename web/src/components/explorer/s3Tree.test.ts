import { describe, expect, it } from "vitest";
import { parseConnectionUrl, buildConnectionUrl } from "../connectionUrl";
import { parseImportList } from "../importUrls";
import { connectionKey, fileKey, flattenExplorer, type ExplorerDataReader, type FileListing, type Loadable } from "./flatten";

const loaded = <Value>(value: Value): Loadable<Value> => ({ status: "loaded", value });

describe("S3 connections", () => {
  it("reads an s3:// address as bucket and folder", () => {
    expect(parseConnectionUrl("s3://my-bucket/backups/scraping/")).toMatchObject({ kind: "s3", database: "my-bucket/backups/scraping", host: "" });
    expect(buildConnectionUrl({ kind: "s3", host: "", port: 0, database: "my-bucket/backups", user: "", tls: false })).toBe("s3://my-bucket/backups");
  });

  it("imports an s3:// line, which has no port", () => {
    const [line] = parseImportList("backups = s3://my-bucket/backups", []);
    expect(line.submission).toMatchObject({ kind: "s3", database: "my-bucket/backups", port: 0, readOnly: true });
  });

  it("lists folders, files and a table file's columns in the tree", () => {
    const listings: Record<string, FileListing> = {
      "": { entries: [{ name: "scraping", path: "scraping", folder: true, size: 0 }, { name: "notes.txt", path: "notes.txt", folder: false, size: 12, view: "text" }] },
      scraping: { entries: [{ name: "part-0.parquet", path: "scraping/part-0.parquet", folder: false, size: 2048, view: "table" }], nextToken: "more" },
    };
    const data: ExplorerDataReader = {
      databases: () => undefined, schemas: () => undefined, objects: () => undefined, description: () => undefined,
      files: (_profileId, folder) => (listings[folder] ? loaded(listings[folder]) : undefined),
      fileDescription: () => loaded({ path: "", files: 1, bytes: 2048, columns: [{ name: "price", type: "DOUBLE", nullable: true, ordinal: 1, isPrimaryKey: false }] }),
    };
    const expanded = new Set([connectionKey("s3"), fileKey("s3", "scraping"), fileKey("s3", "scraping/part-0.parquet")]);
    const rows = flattenExplorer({ profiles: [{ id: "s3", kind: "s3", name: "Backups" }], expanded, data });
    expect(rows.map((row) => `${row.depth} ${row.type}${row.type === "file" ? ` ${row.entry.path} ${row.expandable}` : row.type === "column" ? ` ${row.column.name}` : ""}`)).toEqual([
      "0 connection", "1 file scraping true", "2 file scraping/part-0.parquet true", "3 column price", "2 fileMore", "1 file notes.txt false",
    ]);
  });

  it("expands a file by the view the server gives, not by its name", () => {
    const entries = [
      { name: "sales.csv", path: "sales.csv", folder: false, size: 40, view: "table" as const },
      { name: "old.parquet", path: "old.parquet", folder: false, size: 40 },
      { name: "logo.png", path: "logo.png", folder: false, size: 40, view: "image" as const },
    ];
    const data: ExplorerDataReader = {
      databases: () => undefined, schemas: () => undefined, objects: () => undefined, description: () => undefined,
      files: () => loaded({ entries }),
      fileDescription: () => loaded({ path: "sales.csv", files: 1, bytes: 40, columns: [{ name: "city", type: "VARCHAR", nullable: true, ordinal: 1, isPrimaryKey: false }] }),
    };
    const expanded = new Set([connectionKey("s3"), ...entries.map((entry) => fileKey("s3", entry.path))]);
    const rows = flattenExplorer({ profiles: [{ id: "s3", kind: "s3", name: "Backups" }], expanded, data });
    expect(rows.map((row) => (row.type === "file" ? `${row.entry.name} ${row.expandable}` : row.type === "column" ? `column ${row.column.name}` : row.type))).toEqual([
      "connection", "sales.csv true", "column city", "old.parquet false", "logo.png false",
    ]);
  });
});
