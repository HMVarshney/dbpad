import type { ComponentChildren } from "preact";

export const INPUT_CLASS = "w-full rounded border border-control bg-field px-2.5 py-1.5 outline-none focus:border-accent focus:ring-1 focus:ring-accent disabled:opacity-60";
export const PRIMARY_BUTTON_CLASS = "btn-primary";
export const DANGER_BUTTON_CLASS = "btn-danger";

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
      <span class={props.destructive ? "text-danger" : ""}>{props.label}</span>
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

/** Segmented bar of native radio buttons. */
export function ChoiceBar<Value extends string>(props: {
  label: string; name: string; value: Value; options: readonly { value: Value; label: string; danger?: boolean }[];
  onChange: (value: Value) => void; hint?: string;
}) {
  return (
    <div class="flex flex-col gap-1" role="radiogroup" aria-label={props.label}>
      <span class="text-fg-muted">{props.label}</span>
      <div class="flex h-[30px] gap-0.5 rounded-lg border border-control bg-field p-0.5">
        {props.options.map((option) => (
          <label key={option.value} class={`choice-segment flex flex-1 cursor-pointer items-center justify-center whitespace-nowrap rounded px-2 text-fg-muted transition-colors ${option.danger ? "choice-danger" : ""}`}>
            <input
              type="radio" class="sr-only" name={props.name} value={option.value} checked={props.value === option.value}
              onChange={() => props.onChange(option.value)}
            />
            {option.label}
          </label>
        ))}
      </div>
      {props.hint && <span class="text-[12px] text-fg-muted">{props.hint}</span>}
    </div>
  );
}

/** Native checkbox drawn as a switch. */
export function SwitchRow(props: {
  name: string; label: string; hint: string; checked: boolean; onChange: (checked: boolean) => void; disabled?: boolean;
}) {
  return (
    <label class={`flex items-center justify-between gap-3 ${props.disabled ? "" : "cursor-pointer"}`}>
      <span class="min-w-0">
        <span class="block">{props.label}</span>
        <span class="block text-[12px] text-fg-muted">{props.hint}</span>
      </span>
      <input
        type="checkbox" role="switch" class="switch" name={props.name} checked={props.checked}
        disabled={props.disabled}
        onChange={(changeEvent) => props.onChange(changeEvent.currentTarget.checked)}
      />
    </label>
  );
}
