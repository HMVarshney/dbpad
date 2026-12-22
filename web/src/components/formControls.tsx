import type { ComponentChildren } from "preact";

export const INPUT_CLASS = "w-full rounded border border-line bg-bg-0 px-2 py-1 outline-none focus:border-accent disabled:opacity-60";
export const PRIMARY_BUTTON_CLASS = "btn !bg-accent !px-3 !text-white";
export const DANGER_BUTTON_CLASS = "btn !bg-red-600 !px-3 !text-white";

export function Field({ label, children }: { label: string; children: ComponentChildren }) {
  return (
    <label class="flex flex-col gap-1">
      <span class="text-fg-muted">{label}</span>
      {children}
    </label>
  );
}

export function CheckboxRow(props: {
  label: string; checked: boolean; onChange: (checked: boolean) => void; testId?: string; disabled?: boolean; hint?: string; destructive?: boolean;
}) {
  return (
    <label class={`flex items-start gap-2 ${props.disabled ? "opacity-50" : ""}`} title={props.hint}>
      <input
        type="checkbox" class="mt-0.5" data-testid={props.testId} checked={props.checked} disabled={props.disabled}
        onChange={(changeEvent) => props.onChange(changeEvent.currentTarget.checked)}
      />
      <span class={props.destructive ? "text-red-400" : ""}>{props.label}</span>
    </label>
  );
}

export function SummaryTable({ lines, testId }: { lines: { label: string; value: string }[]; testId: string }) {
  return (
    <dl class="grid grid-cols-[80px_1fr] gap-x-3 gap-y-1 rounded border border-line bg-bg-1 p-2" data-testid={testId}>
      {lines.map((line) => (
        <>
          <dt class="text-fg-muted">{line.label}</dt>
          <dd class="m-0 break-all">{line.value}</dd>
        </>
      ))}
    </dl>
  );
}
