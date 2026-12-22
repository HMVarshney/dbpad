import { signal } from "@preact/signals";

/** An in-app replacement for window.confirm/alert (WKWebView never shows the native ones). */
export interface DialogRequest {
  kind: "confirm" | "alert";
  title: string;
  message: string;
  confirmLabel: string;
  cancelLabel: string;
  destructive: boolean;
  /** Typed confirmation: the confirm button stays disabled until this exact text is typed (a key or connection name). */
  typedText?: string;
  /** Statement text shown in a scrolling box under the message. */
  sqlPreview?: string;
  resolve: (confirmed: boolean) => void;
}

/** The dialog currently shown; further requests queue behind it. */
export const activeDialog = signal<DialogRequest | null>(null);
const queuedDialogs: DialogRequest[] = [];

function showNext(): void {
  activeDialog.value = queuedDialogs.shift() ?? null;
}

function enqueue(dialogRequest: DialogRequest): void {
  if (activeDialog.peek()) queuedDialogs.push(dialogRequest);
  else activeDialog.value = dialogRequest;
}

/** Settles `settledDialog` only if it is still the one shown, so duplicate key/click events cannot settle the next one. */
export function settleDialog(settledDialog: DialogRequest, confirmed: boolean): void {
  if (activeDialog.peek() !== settledDialog) return;
  showNext();
  settledDialog.resolve(confirmed);
}

export function confirmDialog(options: {
  title: string; message: string; confirmLabel: string; cancelLabel?: string; destructive?: boolean; sqlPreview?: string;
}): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    enqueue({
      kind: "confirm", ...options, cancelLabel: options.cancelLabel ?? "Cancel", destructive: options.destructive ?? false, resolve,
    });
  });
}

/** Like `confirmDialog`, but the user must type `typedText` before the confirm button works (prod safety). */
export function typedConfirmDialog(options: {
  title: string; message: string; confirmLabel: string; typedText: string; cancelLabel?: string;
}): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    enqueue({
      kind: "confirm", ...options, cancelLabel: options.cancelLabel ?? "Cancel", destructive: true, resolve,
    });
  });
}

export function alertDialog(options: { title: string; message: string }): Promise<void> {
  return new Promise<void>((resolve) => {
    enqueue({
      kind: "alert", ...options, confirmLabel: "OK", cancelLabel: "Cancel", destructive: false, resolve: () => resolve(),
    });
  });
}
