import { afterEach, describe, expect, it, vi } from "vitest";
import type { FileContent } from "../types";
import { closeFilePreview, filePreview, openFilePreview } from "./filePreview";

const answers: { resolve: (content: FileContent) => void; reject: (error: Error) => void }[] = [];
vi.mock("../api", () => ({
  fetchFileContent: () => new Promise<FileContent>((resolve, reject) => { answers.push({ resolve, reject }); }),
}));

const textContent = (path: string, text: string): FileContent => ({ path, kind: "text", text, size: text.length, truncated: false });
const shownText = () => {
  const preview = filePreview.value;
  return preview?.status === "loaded" ? preview.content.text : preview?.status;
};

describe("file preview", () => {
  afterEach(() => { closeFilePreview(); answers.length = 0; });

  it("shows the answer, or the error message", async () => {
    const loading = openFilePreview("s3", "a.log");
    expect(shownText()).toBe("loading");
    answers[0].resolve(textContent("a.log", "first"));
    await loading;
    expect(shownText()).toBe("first");
    const failing = openFilePreview("s3", "b.bin");
    answers[1].reject(new Error("this is not a text file"));
    await failing;
    expect(filePreview.value).toMatchObject({ status: "error", message: "this is not a text file" });
  });

  it("drops the answer for a file that was replaced, also when it is the same file again", async () => {
    const first = openFilePreview("s3", "a.log");
    const second = openFilePreview("s3", "a.log");
    answers[0].resolve(textContent("a.log", "stale"));
    await first;
    expect(shownText()).toBe("loading");
    answers[1].resolve(textContent("a.log", "fresh"));
    await second;
    expect(shownText()).toBe("fresh");
  });

  it("stays closed when the answer or error arrives late", async () => {
    const answered = openFilePreview("s3", "a.log");
    closeFilePreview();
    answers[0].resolve(textContent("a.log", "late"));
    await answered;
    expect(filePreview.value).toBeNull();
    const failed = openFilePreview("s3", "b.log");
    closeFilePreview();
    answers[1].reject(new Error("late"));
    await failed;
    expect(filePreview.value).toBeNull();
  });
});
