/** AI access (the dbpad-mcp program): when the switch is allowed and which requests a save sends, in which order. */
import type { ConnectionTestResult, Kind } from "../types";

export interface AiAccessSettings {
  kind: Kind;
  prod: boolean;
  /** AI access connects as the connection's own user; counts outside production only. */
  aiUsesMainUser: boolean;
  /** A database user, a Redis ACL user, or for S3 the access key ID of a read-only key. */
  readOnlyUser: string;
}

/** The read-only user as it is saved: "" = AI access connects as the connection's own user. */
export function chosenReadOnlyUser(settings: AiAccessSettings): string {
  return !settings.prod && settings.aiUsesMainUser ? "" : settings.readOnlyUser.trim();
}

/** True when access cannot be saved as on: a read-only user is required (production) or was chosen, but not entered. */
export function aiAccessNeedsReadOnlyUser(settings: AiAccessSettings): boolean {
  return (settings.prod || !settings.aiUsesMainUser) && chosenReadOnlyUser(settings) === "";
}

/** The switch as it counts: what the user chose, unless the connection no longer allows it. */
export function effectiveAiAccess(settings: AiAccessSettings, wantedAccess: boolean): boolean {
  return wantedAccess && !aiAccessNeedsReadOnlyUser(settings);
}

/** What the form holds about AI access besides the passwords. */
export interface AiFields {
  aiUsesMainUser: boolean;
  readOnlyUser: string;
  aiAccess: boolean;
}

/**
 * The AI fields after the form's kind changed. A user of one kind means nothing to another (a database user is not an
 * S3 access key), so they start empty, except when going back to the kind the connection was saved as.
 */
export function aiFieldsForKind(kind: Kind, original: AiFields & { kind: Kind }): AiFields {
  if (kind !== original.kind) return { aiUsesMainUser: true, readOnlyUser: "", aiAccess: false };
  return { aiUsesMainUser: original.aiUsesMainUser, readOnlyUser: original.readOnlyUser, aiAccess: original.aiAccess };
}

export interface ReadOnlyPasswordInput {
  kind: Kind;
  /** The kind the saved password was entered for; omitted for a connection not saved yet. */
  savedKind?: Kind;
  readOnlyUser: string;
  readOnlyPassword: string;
  removeReadOnlyPassword: boolean;
  hasSavedPassword: boolean;
  isShared: boolean;
}

/** undefined = leave the saved read-only password alone, "" = delete it. */
export function readOnlyPasswordChange(input: ReadOnlyPasswordInput): string | undefined {
  const canDelete = input.hasSavedPassword && !input.isShared;
  // a password left without its user could not be removed later, and a different user would silently get it
  if (input.readOnlyUser.trim() === "") return canDelete ? "" : undefined;
  // nor may it be tried as the password (or S3 secret) of another kind of connection
  if (canDelete && input.savedKind !== undefined && input.savedKind !== input.kind && input.readOnlyPassword === "") return "";
  if (input.removeReadOnlyPassword) return "";
  return input.readOnlyPassword === "" ? undefined : input.readOnlyPassword;
}

export type SaveStep = "disableAccess" | "saveProfile" | "savePassword" | "enableAccess";

export interface SavePlanInput {
  /** Team connections live in a file the app never writes; only the password and the switch are saved. */
  isShared: boolean;
  /** AI access as the server has it now (false for a connection not created yet). */
  savedAiAccess: boolean;
  wantedAiAccess: boolean;
  /** undefined = leave the saved read-only password alone, "" = delete it. */
  readOnlyPassword: string | undefined;
  /** See readOnlyUserNeedsCheck. */
  needsCheck: boolean;
}

export interface ConnectionTarget {
  host: string;
  port: number;
  readOnlyUser: string;
}

/** Whether the server must be asked about the read-only user: it, its password or its server is new, or access was off. */
export function readOnlyUserNeedsCheck(
  target: ConnectionTarget, stored: ConnectionTarget | undefined, savedAiAccess: boolean, passwordChanged: boolean,
): boolean {
  if (target.readOnlyUser === "") return false;
  return !savedAiAccess || passwordChanged || !stored
    || target.readOnlyUser !== stored.readOnlyUser || target.host !== stored.host || target.port !== stored.port;
}

/** Access is turned off before anything else changes, and turned on only after everything it relies on is saved. */
export function planSave(input: SavePlanInput): SaveStep[] {
  const steps: SaveStep[] = [];
  // an unchecked user must not be in use while the question about it is open
  if (input.savedAiAccess && (!input.wantedAiAccess || input.needsCheck)) steps.push("disableAccess");
  if (!input.isShared) steps.push("saveProfile");
  if (input.readOnlyPassword !== undefined) steps.push("savePassword");
  if (input.wantedAiAccess) steps.push("enableAccess");
  return steps;
}

export interface SaveOutcome {
  savedSteps: SaveStep[];
  /** The failed step and the ones after it; empty when everything was saved. */
  unsavedSteps: SaveStep[];
  failure?: unknown;
}

/** Runs the steps in order and stops at the first that throws. */
export async function runSavePlan(steps: readonly SaveStep[], performStep: (step: SaveStep) => Promise<void>): Promise<SaveOutcome> {
  for (let i = 0; i < steps.length; i++) {
    try {
      await performStep(steps[i]);
    } catch (failure) {
      return { savedSteps: steps.slice(0, i), unsavedSteps: steps.slice(i), failure };
    }
  }
  return { savedSteps: [...steps], unsavedSteps: [] };
}

/** What the server says about the read-only user. */
export interface ReadOnlyCheck {
  checked: boolean;
  canChange: string[];
  /** Why the check failed; absent or "" when it did not. */
  message?: string;
}

/** The lines under "Test connection" for the read-only user. */
export function describeReadOnlyTest(kind: Kind, result: ConnectionTestResult): { text: string; warning?: string } {
  const label = aiAccessTexts(kind).readOnlyLabel;
  if (!result.ok) return { text: `${label}: ${result.message}` };
  const connected = `${label}: connected in ${result.latencyMs} ms`;
  const check = result.readOnlyCheck;
  if (!check) return { text: connected, warning: "dbpad can't check that it is read-only." };
  const incomplete = check.message ? `Could not check everything: ${check.message}` : "";
  if (check.canChange.length > 0) return { text: connected, warning: `It can write: ${[...check.canChange, incomplete].filter(Boolean).join("; ")}` };
  return check.checked ? { text: `${connected} · can only read` } : { text: connected, warning: incomplete };
}

/** What to ask before AI access is turned on with this user; undefined = nothing to warn about. */
export function readOnlyUserWarning(readOnlyUser: string, check: ReadOnlyCheck): { title: string; message: string } | undefined {
  if (check.canChange.length > 0) {
    return {
      title: "This user can write",
      message: `“${readOnlyUser}” is not read-only. It can change:\n${check.canChange.map((right) => `• ${right}`).join("\n")}\n${check.message ? `\nNot everything could be checked: ${check.message}\n` : ""}\ndbpad still allows only reading statements, but the database itself would not stop a write.`,
    };
  }
  if (check.message) {
    return {
      title: "Could not check this user",
      message: `dbpad could not check that “${readOnlyUser}” is read-only: ${check.message}`,
    };
  }
  return undefined;
}

const STEP_NAMES: Record<SaveStep, string> = {
  disableAccess: "turning AI access off",
  saveProfile: "the connection",
  savePassword: "the read-only password",
  enableAccess: "turning AI access on",
};

/** The error line of a failed save; says what did get saved when some of it did. */
export function describeSaveFailure(outcome: SaveOutcome, failureMessage: string, kind?: Kind): string {
  if (outcome.savedSteps.length === 0) return failureMessage;
  const stepName = (step: SaveStep) => (kind === "s3" && step === "savePassword" ? aiAccessTexts("s3").passwordName : STEP_NAMES[step]);
  const nameList = (steps: readonly SaveStep[]) => steps.map(stepName).join(", ");
  return `Saved: ${nameList(outcome.savedSteps)}. Not saved: ${nameList(outcome.unsavedSteps)}. ${failureMessage}`;
}

/** How to start dbpad-mcp so that it reads the same files as this app; an empty command = it is not installed. */
export interface AiAccessProgram {
  command: string;
  arguments: string[];
}

function quoteForShell(word: string): string {
  return `"${word.replace(/["$`]/g, "\\$&")}"`;
}

export function mcpSetupCommand(program: AiAccessProgram): string {
  const argumentWords = program.arguments.map((argument) => (/^-[a-z-]+$/.test(argument) ? argument : quoteForShell(argument)));
  return ["claude mcp add --scope user dbpad --", quoteForShell(program.command), ...argumentWords].join(" ");
}

export interface AiAccessTexts {
  switchHint: string;
  sameUserLabel: string;
  readOnlyLabel: string;
  /** What "the same user" means for safety. */
  sameUserHint: string;
  userField: string;
  passwordField: string;
  /** In the middle of a sentence. */
  passwordName: string;
  userHint: string;
  productionHint: string;
  teamFileBlocks: string;
  needsUser: string;
  notice: string;
}

const DATABASE_TEXTS: AiAccessTexts = {
  switchHint: "Lets AI tools run read-only queries",
  sameUserLabel: "Same user",
  readOnlyLabel: "Read-only user",
  sameUserHint: "dbpad still allows only reading statements, but the database itself would not stop a write.",
  userField: "Read-only user",
  passwordField: "Read-only password",
  passwordName: "the read-only password",
  userHint: "A database user without write rights; AI access connects as this user.",
  productionHint: "Production connections need one; if your main user is already read-only, enter the same one.",
  teamFileBlocks: "A production connection needs a read-only user, and the team file sets none.",
  needsUser: "Enter a read-only user for AI access, or turn AI access off.",
  notice: "Query results, and statements run here before, are sent to the AI provider you use.",
};

const KIND_TEXTS: Record<Kind, AiAccessTexts> = {
  postgres: DATABASE_TEXTS,
  clickhouse: DATABASE_TEXTS,
  redis: {
    ...DATABASE_TEXTS,
    switchHint: "Lets AI tools read keys",
    sameUserHint: "dbpad still allows only reading commands, but Redis itself would not stop a write.",
    userHint: "An ACL user without write rights (Redis 6 or later); AI access connects as this user.",
    notice: "Key names and values, and commands run here before, are sent to the AI provider you use.",
  },
  s3: {
    switchHint: "Lets AI tools read files and run read-only queries",
    sameUserLabel: "Same login",
    readOnlyLabel: "Read-only key",
    sameUserHint: "dbpad only ever reads files on S3, and AI tools stay inside this connection's folder.",
    userField: "Read-only access key ID",
    passwordField: "Read-only secret access key",
    passwordName: "the read-only secret access key",
    userHint: "An access key that can only read; AI access signs in with it. dbpad can't check that this key is read-only.",
    productionHint: "Production connections need one; if your own key is already read-only, enter the same one.",
    teamFileBlocks: "A production connection needs a read-only key, and the team file sets none.",
    needsUser: "Enter a read-only access key ID for AI access, or turn AI access off.",
    notice: "File names, file contents, query results, and statements run here before, are sent to the AI provider you use.",
  },
};

export function aiAccessTexts(kind: Kind): AiAccessTexts {
  return KIND_TEXTS[kind] ?? DATABASE_TEXTS;
}
