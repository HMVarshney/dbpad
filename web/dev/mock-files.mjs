// Mock S3 connection (mock-server.mjs --s3): the files endpoints (list, describe, content, refresh) with invented names.
// Table tabs and consoles on these files get their rows from the server's ordinary /api/query answer.
import zlib from "node:zlib";

export const s3Profile = { id: "s3-local", name: "Sample Bucket", kind: "s3", host: "", port: 0, database: "sample-bucket/shop", user: "", tls: true, readOnly: true, prod: false, origin: "personal", hasPassword: false };

const CRC_TABLE = Array.from({ length: 256 }, (_, byteValue) => {
  let remainder = byteValue;
  for (let i = 0; i < 8; i++) remainder = remainder & 1 ? 0xedb88320 ^ (remainder >>> 1) : remainder >>> 1;
  return remainder >>> 0;
});

function pngChunk(chunkType, chunkData) {
  const typedData = Buffer.concat([Buffer.from(chunkType), chunkData]);
  let checksum = 0xffffffff;
  for (const byteValue of typedData) checksum = CRC_TABLE[(checksum ^ byteValue) & 0xff] ^ (checksum >>> 8);
  const chunkBytes = Buffer.alloc(typedData.length + 8);
  chunkBytes.writeUInt32BE(chunkData.length, 0);
  typedData.copy(chunkBytes, 4);
  chunkBytes.writeUInt32BE((checksum ^ 0xffffffff) >>> 0, typedData.length + 4);
  return chunkBytes;
}

/** A small RGB gradient. */
function gradientPng(width, height) {
  const header = Buffer.alloc(13);
  header.writeUInt32BE(width, 0);
  header.writeUInt32BE(height, 4);
  header.set([8, 2, 0, 0, 0], 8);
  const scanlines = Buffer.alloc(height * (1 + width * 3));
  for (let rowIndex = 0; rowIndex < height; rowIndex++) {
    for (let columnIndex = 0; columnIndex < width; columnIndex++) {
      scanlines.set([(columnIndex * 255) / width, (rowIndex * 255) / height, 160], rowIndex * (1 + width * 3) + 1 + columnIndex * 3);
    }
  }
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    pngChunk("IHDR", header), pngChunk("IDAT", zlib.deflateSync(scanlines)), pngChunk("IEND", Buffer.alloc(0)),
  ]);
}

const LOGO_PNG = gradientPng(160, 90);
const CSV_TEXT = "order_id,city,amount\n1,Springfield,12.50\n2,Riverton,7.00\n";
const LOG_TEXT = "2026-01-05 10:00:00 INFO service started\n2026-01-05 10:00:02 WARN <img src=x onerror=\"window.injected=true\"> is only text\n2026-01-05 10:00:05 INFO ready\n";
const LONG_TEXT = Array.from({ length: 2000 }, (_, index) => `line ${index + 1}: request handled`).join("\n");

const textFile = (path, view, text, extra = {}) => ({ path, view, content: { kind: "text", text, truncated: false }, size: text.length, ...extra });
const FILES = [
  textFile("exports/orders-01.csv", "table", CSV_TEXT),
  textFile("exports/orders-02.csv", "table", CSV_TEXT),
  textFile("customers.csv", "table", "customer_id,name\n1,Sample One\n2,Sample Two\n"),
  textFile("events.jsonl", "table", '{"event":"open","count":1}\n{"event":"close","count":2}\n'),
  textFile("app.log", "text", LOG_TEXT),
  textFile("archive.log.gz", "text", LONG_TEXT, { size: 214_000, content: { kind: "text", text: LONG_TEXT, truncated: true } }),
  textFile("empty.txt", "text", ""),
  { path: "logo.png", view: "image", content: { kind: "image", mime: "image/png", base64: LOGO_PNG.toString("base64"), truncated: false }, size: LOGO_PNG.length },
  { path: "blob.bin", size: 4096 },
  textFile("cold.csv", "table", CSV_TEXT, { archived: true }),
];

const TABLE_COLUMNS = [["order_id", "BIGINT"], ["city", "VARCHAR"], ["amount", "DOUBLE"]];

function folderEntries(folder) {
  const prefix = folder === "" ? "" : `${folder.replace(/\/$/, "")}/`;
  const folderNames = new Set();
  const fileEntries = [];
  for (const file of FILES) {
    if (!file.path.startsWith(prefix)) continue;
    const [name, ...deeperParts] = file.path.slice(prefix.length).split("/");
    if (deeperParts.length > 0) folderNames.add(name);
    else fileEntries.push({ name, path: file.path, folder: false, size: file.size, view: file.view, archived: file.archived });
  }
  return [...[...folderNames].map((name) => ({ name, path: `${prefix}${name}/`, folder: true, size: 0 })), ...fileEntries];
}

/** Returns true when the request was a files request (and has been answered). */
export async function handleFilesRequest(request, response, url, profiles, sendJson) {
  const match = /^\/api\/profiles\/([^/]+)\/files(\/describe|\/content|\/refresh)?$/.exec(url.pathname);
  if (!match) return false;
  const profile = profiles.find((candidate) => candidate.id === decodeURIComponent(match[1]));
  if (!profile) return sendJson(response, 404, { message: "unknown profile" }), true;
  if (profile.kind !== "s3") return sendJson(response, 422, { message: "not an S3 connection" }), true;
  const action = match[2] ?? "";
  const path = url.searchParams.get("path") ?? "";
  if (action === "/refresh") { response.writeHead(204); response.end(); return true; }
  if (action === "") return sendJson(response, 200, { entries: folderEntries(path) }), true;
  const file = FILES.find((candidate) => candidate.path === path);
  if (action === "/describe") {
    const columns = TABLE_COLUMNS.map(([name, type], index) => ({ name, type, nullable: true, ordinal: index + 1, isPrimaryKey: false }));
    return sendJson(response, 200, { path, columns, files: 1, bytes: file?.size ?? 0 }), true;
  }
  if (!file) return sendJson(response, 404, { message: "no such file" }), true;
  if (file.archived) return sendJson(response, 502, { message: "this file is archived in Glacier: restore it in AWS first" }), true;
  if (!file.content) return sendJson(response, 502, { message: "this is not a text file" }), true;
  return sendJson(response, 200, { path, size: file.size, ...file.content }), true;
}
