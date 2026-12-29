import { describe, expect, it, vi } from "vitest";
import type { FileEntry, FileView } from "../../types";
import { fileMenuItems } from "./menus";

// the app's state modules need a browser; building the menu calls none of them
vi.mock("../../state/explorer", () => ({}));
vi.mock("../../state/profiles", () => ({}));
vi.mock("../../state/consoles", () => ({}));
vi.mock("../../state/dumpDialogs", () => ({}));
vi.mock("../../state/store", () => ({}));

const labelsFor = (view: FileView | undefined, folder = false) => {
  const entry: FileEntry = { name: "item", path: "data/item", folder, size: 1, view };
  return fileMenuItems("s3", entry).map((menuItem) => menuItem.label);
};
const COPY_LABELS = ["Copy path", "Copy s3:// address", "Insert path at cursor"];

describe("S3 file menu", () => {
  it("offers what the file's view allows", () => {
    expect(labelsFor("table")).toEqual(["Open", "Query in a new console", "View as text", ...COPY_LABELS]);
    expect(labelsFor("text")).toEqual(["View as text", ...COPY_LABELS]);
    expect(labelsFor(undefined)).toEqual(["View as text", ...COPY_LABELS]);
    expect(labelsFor("image")).toEqual(["View image", ...COPY_LABELS]);
    expect(labelsFor(undefined, true)).toEqual(["Open as one table", "Query in a new console", ...COPY_LABELS]);
  });
});
