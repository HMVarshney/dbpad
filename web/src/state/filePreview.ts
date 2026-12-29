/** The S3 file shown in the preview dialog (text or image). */
import { signal } from "@preact/signals";
import { fetchFileContent } from "../api";
import type { FileContent } from "../types";

export type FilePreview = { profileId: string; path: string } & (
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "loaded"; content: FileContent }
);

export const filePreview = signal<FilePreview | null>(null);

export async function openFilePreview(profileId: string, path: string): Promise<void> {
  const loadingPreview: FilePreview = { profileId, path, status: "loading" };
  filePreview.value = loadingPreview;
  // closed or replaced meanwhile (also by the same file opened again): the late answer is dropped
  const isStillCurrent = () => filePreview.peek() === loadingPreview;
  try {
    const content = await fetchFileContent(profileId, path);
    if (isStillCurrent()) filePreview.value = { profileId, path, status: "loaded", content };
  } catch (requestError) {
    if (isStillCurrent()) filePreview.value = { profileId, path, status: "error", message: requestError instanceof Error ? requestError.message : String(requestError) };
  }
}

export function closeFilePreview(): void {
  filePreview.value = null;
}
