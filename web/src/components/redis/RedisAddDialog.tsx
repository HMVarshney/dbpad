import { useState } from "preact/hooks";
import type { CellValue } from "../../types";
import { INPUT_CLASS, Field } from "../formControls";
import { Modal } from "../Modal";

interface RedisAddDialogProps {
  keyType: string;
  /** The index the new element gets in a list (the end). */
  nextListIndex: number;
  onClose: () => void;
  /** Cells of the new grid row, by column index. */
  onAdd: (cells: [number, CellValue][]) => void;
}

/** The small dialog behind "+": a hash field and value, a list element, a set member or a sorted-set member and score. */
export function RedisAddDialog({ keyType, nextListIndex, onClose, onAdd }: RedisAddDialogProps) {
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [problem, setProblem] = useState("");
  const needsName = keyType === "hash" || keyType === "set" || keyType === "zset";
  const nameLabel = keyType === "hash" ? "Field" : "Member";
  const valueLabel = keyType === "zset" ? "Score" : keyType === "list" ? "Element" : "Value";
  const hasValueInput = keyType === "hash" || keyType === "list" || keyType === "zset";

  const submit = () => {
    if (needsName && name === "") { setProblem(`${nameLabel} cannot be empty.`); return; }
    if (keyType === "zset" && (value.trim() === "" || Number.isNaN(Number(value)))) { setProblem("The score must be a number."); return; }
    if (keyType === "hash") onAdd([[0, name], [1, value]]);
    else if (keyType === "list") onAdd([[0, nextListIndex], [1, value]]);
    else if (keyType === "set") onAdd([[0, name]]);
    else onAdd([[0, name], [1, value]]);
  };

  return (
    <Modal title={`Add to ${keyType}`} onClose={onClose}>
      <form data-testid="redis-add-dialog" class="flex flex-col gap-2" onSubmit={(submitEvent) => { submitEvent.preventDefault(); submit(); }}>
        {needsName && (
          <Field label={nameLabel}>
            <input
              ref={(inputElement) => inputElement?.focus()} data-testid="redis-add-name" autoCapitalize="off" autoCorrect="off" spellcheck={false}
              autocomplete="off" class={`${INPUT_CLASS} font-mono`} value={name} onInput={(inputEvent) => { setName(inputEvent.currentTarget.value); setProblem(""); }}
            />
          </Field>
        )}
        {hasValueInput && (
          <Field label={valueLabel}>
            <input
              ref={(inputElement) => { if (!needsName) inputElement?.focus(); }}
              data-testid="redis-add-value" autoCapitalize="off" autoCorrect="off" spellcheck={false} autocomplete="off"
              class={`${INPUT_CLASS} font-mono`} value={value} onInput={(inputEvent) => { setValue(inputEvent.currentTarget.value); setProblem(""); }}
            />
          </Field>
        )}
        {problem && <p class="m-0 text-red-400" role="alert">{problem}</p>}
        <div class="mt-1 flex justify-end gap-2">
          <button type="button" class="btn" onClick={onClose}>Cancel</button>
          <button type="submit" class="btn !bg-accent !px-3 !text-white" data-testid="redis-add-ok">Add</button>
        </div>
      </form>
    </Modal>
  );
}
