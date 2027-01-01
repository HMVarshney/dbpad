import { useEffect, useState } from "preact/hooks";
import { fetchAiAccessProgram, setClipboard } from "../api";
import { aiAccessTexts, mcpSetupCommand, type AiAccessProgram } from "../state/aiAccess";
import { copyText } from "../state/explorer";
import type { Kind } from "../types";
import { ChoiceBar, Field, INPUT_CLASS, SwitchRow } from "./formControls";

interface AiAccessSectionProps {
  kind: Kind;
  /** S3: the connection signs in with a named AWS profile, which AI access cannot use in production. */
  usesAwsProfile: boolean;
  aiUsesMainUser: boolean;
  readOnlyUser: string;
  readOnlyPassword: string;
  removeReadOnlyPassword: boolean;
  hasSavedPassword: boolean;
  /** The switch as it counts: false while the connection does not allow it. */
  aiAccess: boolean;
  needsReadOnlyUser: boolean;
  prod: boolean;
  /** Team connection: the user name comes from the team file; the password and the switch are still the user's own. */
  isShared: boolean;
  saving: boolean;
  onAiUsesMainUser: (aiUsesMainUser: boolean) => void;
  onReadOnlyUser: (readOnlyUser: string) => void;
  onReadOnlyPassword: (readOnlyPassword: string) => void;
  onRemoveReadOnlyPassword: (removeReadOnlyPassword: boolean) => void;
  onAiAccess: (aiAccess: boolean) => void;
}

function SetupLine() {
  const [program, setProgram] = useState<AiAccessProgram | undefined>(undefined);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    let cancelled = false;
    // without the program there is simply no setup line to show
    fetchAiAccessProgram()
      .then((fetchedProgram) => { if (!cancelled) setProgram(fetchedProgram); })
      .catch(() => undefined);
    return () => { cancelled = true; };
  }, []);

  if (!program?.command) return null;
  const setupCommand = mcpSetupCommand(program);
  const copySetupCommand = async () => {
    await setClipboard(setupCommand).catch(() => copyText(setupCommand));
    setCopied(true);
  };
  return (
    <div class="flex items-center gap-2" data-testid="ai-setup">
      <code class="min-w-0 flex-1 select-text break-all rounded border border-line bg-bg-1 px-2 py-1 font-mono text-[11px]">{setupCommand}</code>
      <button type="button" class="btn-secondary" onClick={() => void copySetupCommand()}>{copied ? "Copied" : "Copy"}</button>
    </div>
  );
}

export function AiAccessSection(props: AiAccessSectionProps) {
  const texts = aiAccessTexts(props.kind);
  const hasReadOnlyUser = props.readOnlyUser.trim() !== "";
  const usesMainUser = !props.prod && props.aiUsesMainUser;
  const asksForReadOnlyUser = !usesMainUser;
  // nothing to fill in here: the user of a team connection can only be set in the team file
  const teamFileBlocksAccess = props.isShared && props.needsReadOnlyUser;
  return (
    <fieldset disabled={props.saving} class="flex min-w-0 shrink-0 flex-col gap-3 border-t border-line pt-4" data-testid="ai-access">
      <SwitchRow
        name="aiAccess" label="AI access" hint={texts.switchHint}
        checked={props.aiAccess} disabled={teamFileBlocksAccess} onChange={props.onAiAccess}
      />
      {teamFileBlocksAccess && (
        <p class="m-0 text-[12px] text-warning" data-testid="ai-blocked">
          {texts.teamFileBlocks}
        </p>
      )}
      {props.aiAccess && (
        <>
          {/* production always needs a read-only user; a team connection's user comes from the team file */}
          {!props.prod && !props.isShared && (
            <ChoiceBar
              label="AI access connects as" name="aiUser" value={props.aiUsesMainUser ? "main" : "readOnly"}
              options={[{ value: "main", label: texts.sameUserLabel }, { value: "readOnly", label: texts.readOnlyLabel }]}
              onChange={(chosenUser) => props.onAiUsesMainUser(chosenUser === "main")}
              hint={usesMainUser ? texts.sameUserHint : undefined}
            />
          )}
          {asksForReadOnlyUser && (
            <>
              <div class="grid grid-cols-2 gap-3">
                <Field label={texts.userField}>
                  <input
                    autoCapitalize="off" autoCorrect="off" spellcheck={false} autoComplete="off"
                    name="readOnlyUser" class={INPUT_CLASS} value={props.readOnlyUser} disabled={props.isShared}
                    onInput={(inputEvent) => props.onReadOnlyUser(inputEvent.currentTarget.value)}
                  />
                </Field>
                <Field label={texts.passwordField}>
                  <input
                    autoCapitalize="off" autoCorrect="off" spellcheck={false} autoComplete="off"
                    type="password" name="readOnlyPassword" class={INPUT_CLASS} value={props.readOnlyPassword}
                    disabled={!hasReadOnlyUser || props.removeReadOnlyPassword}
                    placeholder={props.hasSavedPassword ? "saved" : ""}
                    onInput={(inputEvent) => props.onReadOnlyPassword(inputEvent.currentTarget.value)}
                  />
                </Field>
              </div>
              <div class="-mt-1 flex items-start justify-between gap-3 text-[12px] text-fg-muted">
                <span>
                  {texts.userHint}
                  {props.prod && !props.isShared && ` ${texts.productionHint}`}
                </span>
                {props.hasSavedPassword && (
                  <label class="flex shrink-0 items-center gap-1.5">
                    <input
                      type="checkbox" name="removeReadOnlyPassword" checked={props.removeReadOnlyPassword}
                      onChange={(changeEvent) => props.onRemoveReadOnlyPassword(changeEvent.currentTarget.checked)}
                    />
                    Remove saved password
                  </label>
                )}
              </div>
            </>
          )}
          {props.prod && props.usesAwsProfile && (
            <p class="m-0 text-[12px] text-warning" data-testid="ai-aws-profile">
              This connection uses an AWS profile, but AI access in production still needs an access key of its own.
            </p>
          )}
          <p class="m-0 text-[12px] text-fg-muted" data-testid="ai-notice">{texts.notice}</p>
          <SetupLine />
        </>
      )}
    </fieldset>
  );
}
