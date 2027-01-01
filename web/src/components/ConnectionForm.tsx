import { defaultPort, parseConnectionUrl } from "./connectionUrl";
import { useRef, useState } from "preact/hooks";
import { checkReadOnlyUser, fetchProfilePassword, setAiAccess, setReadOnlyPassword } from "../api";
import { copyConnectionUrl } from "../state/explorer";
import {
  aiAccessNeedsReadOnlyUser, aiAccessTexts, aiFieldsForKind, describeReadOnlyTest, chosenReadOnlyUser, describeSaveFailure, effectiveAiAccess, planSave, readOnlyPasswordChange, readOnlyUserNeedsCheck, readOnlyUserWarning,
  runSavePlan, type SaveStep,
} from "../state/aiAccess";
import { confirmDialog } from "../state/dialogs";
import { AiAccessSection } from "./AiAccessSection";
import { AlertTriangle, Check, CircleCheck, CircleX, Eye, EyeOff, Link2, Loader2, X } from "lucide-preact";
import { connectionSectionOf } from "./explorer/flatten";
import type { ConnectionEnvironment, ConnectionTestResult, TestSubmission, Profile, ProfileInput, ProfileSubmission, S3Engine } from "../types";
import {
  createConnection, importUrlsOpen, openFirstConsole, reloadProfiles, testConnection, updateConnection, type ConnectionFormRequest,
} from "../state/profiles";
import { ENGINES } from "./EngineTile";
import { ChoiceBar, Field, INPUT_CLASS, SwitchRow } from "./formControls";
import { Modal } from "./Modal";
import { passwordStoreName, thisComputer } from "../platform";

const COLOR_SWATCHES = ["#ef4444", "#f59e0b", "#22c55e", "#06b6d4", "#4c8dff", "#a855f7"];

type ConnectionKind = ProfileInput["kind"];
const ENGINE_KINDS: readonly ConnectionKind[] = ["postgres", "clickhouse", "redis", "s3"];
type ClickHouseProtocol = "http" | "native";

interface FormValues {
  name: string;
  kind: ConnectionKind;
  host: string;
  portText: string;
  database: string;
  user: string;
  password: string;
  removePassword: boolean;
  /** Outside production: AI access connects as the main user instead of a read-only one. */
  aiUsesMainUser: boolean;
  readOnlyUser: string;
  readOnlyPassword: string;
  removeReadOnlyPassword: boolean;
  aiAccess: boolean;
  tls: boolean;
  protocol: ClickHouseProtocol;
  prod: boolean;
  readOnly: boolean;
  color: string;
  environment: ConnectionEnvironment;
  region: string;
  awsProfile: string;
  engine: S3Engine;
}

function initialValues(request: ConnectionFormRequest): FormValues {
  const source = request.profile ?? request.duplicateOf;
  if (!source) {
    return {
      name: "", kind: "postgres", host: "", portText: "", database: "", user: "", password: "",
      removePassword: false, aiUsesMainUser: true, readOnlyUser: "", readOnlyPassword: "", removeReadOnlyPassword: false, aiAccess: false, tls: false, protocol: "http", prod: false, readOnly: false, color: "", environment: "dev",
      region: "", awsProfile: "", engine: "",
    };
  }
  return {
    name: request.duplicateOf ? `${source.name} copy` : source.name,
    kind: source.kind,
    host: source.host,
    portText: source.port ? String(source.port) : "",
    region: source.region ?? "",
    awsProfile: source.awsProfile ?? "",
    engine: source.engine ?? "",
    database: source.database,
    user: source.user,
    password: "",
    removePassword: false,
    aiUsesMainUser: !source.readOnlyUser,
    readOnlyUser: source.readOnlyUser ?? "",
    readOnlyPassword: "",
    removeReadOnlyPassword: false,
    // a duplicate starts without AI access: it is opted in connection by connection
    aiAccess: request.profile?.aiAccess ?? false,
    tls: source.tls,
    protocol: source.protocol === "native" ? "native" : "http",
    prod: source.prod,
    readOnly: source.readOnly,
    color: source.color ?? "",
    // a connection saved before sections existed shows the section the sidebar already puts it in
    environment: source.environment ?? (connectionSectionOf({ host: source.host }) === "local" ? "local" : "dev"),
  };
}

function buildInput(formValues: FormValues): ProfileInput {
  const enteredPort = Number(formValues.portText);
  if (formValues.kind === "s3") {
    return {
      name: formValues.name.trim(), kind: "s3", host: formValues.host.trim(),
      port: formValues.host.trim() !== "" && Number.isFinite(enteredPort) ? enteredPort : 0,
      database: formValues.database.trim().replace(/^s3:\/\//i, "").replace(/^\/+|\/+$/g, ""),
      user: formValues.user.trim(), tls: formValues.tls, readOnly: true, prod: formValues.prod,
      ...(formValues.color ? { color: formValues.color } : {}), environment: formValues.environment,
      region: formValues.region.trim(), awsProfile: formValues.awsProfile.trim(), engine: formValues.engine,
      readOnlyUser: chosenReadOnlyUser(formValues),
    };
  }
  const port = formValues.portText.trim() !== "" && Number.isFinite(enteredPort)
    ? enteredPort
    : defaultPort(formValues.kind, formValues.protocol, formValues.tls);
  return {
    name: formValues.name.trim(),
    kind: formValues.kind,
    host: formValues.host.trim(),
    port,
    database: formValues.database.trim(),
    user: formValues.user.trim(),
    tls: formValues.tls,
    ...(formValues.kind === "clickhouse" ? { protocol: formValues.protocol } : {}),
    // sent even when empty, so that clearing the field clears it
    readOnlyUser: chosenReadOnlyUser(formValues),
    readOnly: formValues.readOnly,
    prod: formValues.prod,
    ...(formValues.color ? { color: formValues.color } : {}),
    environment: formValues.environment,
  };
}

/** password: omitted = keep, "" = delete, value = replace (create: omitted when empty). */
function buildSubmission(formValues: FormValues, isEditing: boolean): ProfileSubmission {
  const profileInput = buildInput(formValues);
  if (isEditing && formValues.removePassword) return { ...profileInput, password: "" };
  if (formValues.password !== "") return { ...profileInput, password: formValues.password };
  return profileInput;
}

function TestLine(props: { state: "running" | "connected" | "failed"; text: string; warning?: string; testId: string }) {
  const colours = { running: "bg-bg-3/60 text-fg-muted", connected: "bg-success/10 text-success", failed: "bg-danger/10 text-danger" };
  const Icon = { running: Loader2, connected: CircleCheck, failed: CircleX }[props.state];
  return (
    <div class={`mt-3 flex items-start gap-2 rounded-lg px-3 py-2 ${colours[props.state]}`} role="status" data-testid={props.testId}>
      <Icon size={15} class={`mt-0.5 shrink-0 ${props.state === "running" ? "animate-spin" : ""}`} />
      <div class="max-h-24 min-w-0 flex-1 select-text overflow-auto break-words">
        {props.text}
        {props.warning && <p class="m-0 mt-1 text-warning" data-testid="test-warning">{props.warning}</p>}
      </div>
    </div>
  );
}

/** What the server holds for the connection in the form; moves forward as the steps of a save succeed. */
interface SavedState {
  profileId: string;
  aiAccess: boolean;
  hasPassword: boolean;
  hasReadOnlyPassword: boolean;
  /** The kind the stored read-only password was entered for, which a change of kind leaves behind until it is replaced. */
  readOnlyPasswordKind: Profile["kind"];
}

function savedStateOf(profile: Profile): SavedState {
  return {
    profileId: profile.id, readOnlyPasswordKind: profile.kind, aiAccess: profile.aiAccess,
    hasPassword: profile.hasPassword, hasReadOnlyPassword: profile.hasReadOnlyPassword,
  };
}

interface ConnectionFormProps {
  request: ConnectionFormRequest;
  onClose: () => void;
}

export function ConnectionForm({ request, onClose }: ConnectionFormProps) {
  // a new connection becomes an edited one as soon as it is created, even if a later step of the save fails
  const [editedProfile, setEditedProfile] = useState<Profile | undefined>(request.profile);
  const profileAwaitingConsole = useRef<Profile | undefined>(undefined);
  const [savedState, setSavedState] = useState<SavedState | undefined>(() => request.profile && savedStateOf(request.profile));
  const isEditing = editedProfile !== undefined;
  const isReadOnlyView = editedProfile?.origin === "shared";
  const [formValues, setFormValues] = useState<FormValues>(() => initialValues(request));
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [testResult, setTestResult] = useState<ConnectionTestResult | null>(null);
  const [readOnlyTestResult, setReadOnlyTestResult] = useState<ConnectionTestResult | null>(null);
  const [passwordVisible, setPasswordVisible] = useState(false);
  const [copied, setCopied] = useState(false);
  const [urlProblem, setUrlProblem] = useState("");

  /** The AI fields of `kind`: what was typed for another kind never carries over. */
  const aiValuesFor = (kind: FormValues["kind"], previousValues: FormValues) => {
    if (kind === previousValues.kind) return {};
    const originalValues = initialValues({ ...request, profile: editedProfile ?? request.profile });
    return { ...aiFieldsForKind(kind, originalValues), readOnlyPassword: "", removeReadOnlyPassword: false };
  };

  const changeKind = (kind: FormValues["kind"]) => {
    setFormValues((previousValues) => ({ ...previousValues, ...aiValuesFor(kind, previousValues), kind }));
    setTestResult(null);
  };

  const setValue = <FieldName extends keyof FormValues>(fieldName: FieldName, fieldValue: FormValues[FieldName]) => {
    setFormValues((previousValues) => ({ ...previousValues, [fieldName]: fieldValue }));
    setTestResult(null);
  };

  // A pasted connection URL (redis://host:6379/2, rediss://, postgres://…) fills kind, host, port, user, password,
  // database and TLS instead of ending up in Host, where it would fail as "no such host".
  const applyConnectionUrl = (text: string): boolean => {
    const urlFields = parseConnectionUrl(text);
    if (!urlFields) return false;
    setFormValues((previousValues) => ({
      ...previousValues,
      ...aiValuesFor(urlFields.kind, previousValues),
      kind: urlFields.kind,
      host: urlFields.host,
      portText: urlFields.portText,
      user: urlFields.user || previousValues.user,
      password: urlFields.password || previousValues.password,
      database: urlFields.database || (urlFields.kind === previousValues.kind ? previousValues.database : ""),
      tls: urlFields.tls,
      protocol: urlFields.protocol ?? previousValues.protocol,
      name: previousValues.name || urlFields.name || "",
      ...(urlFields.environment === "prod" ? { prod: true, readOnly: true } : urlFields.environment ? { environment: urlFields.environment } : {}),
    }));
    setTestResult(null);
    setUrlProblem("");
    return true;
  };

  const togglePassword = async () => {
    if (!passwordVisible && savedState?.hasPassword && formValues.password === "") {
      try {
        const savedPassword = await fetchProfilePassword(savedState.profileId);
        setFormValues((previousValues) => ({ ...previousValues, password: previousValues.password || savedPassword }));
      } catch (requestError) {
        setErrorMessage(requestError instanceof Error ? requestError.message : String(requestError));
        return;
      }
    }
    setPasswordVisible(!passwordVisible);
  };

  const setProduction = (isProduction: boolean) => {
    setFormValues((previousValues) => ({
      ...previousValues,
      prod: isProduction,
      readOnly: isProduction ? true : previousValues.readOnly,
    }));
    setTestResult(null);
  };

  const isRedis = formValues.kind === "redis";
  const isS3 = formValues.kind === "s3";
  const portPlaceholder = isS3 ? "" : String(defaultPort(formValues.kind, formValues.protocol, formValues.tls));
  const describeError = (requestError: unknown) => (requestError instanceof Error ? requestError.message : String(requestError));

  const redisIndexProblem = isRedis && !/^\d*$/.test(formValues.database.trim())
    ? "The database index must be a whole number (0, 1, 2, …)."
    : isS3 && formValues.database.trim().replace(/^s3:\/\//i, "").replace(/\//g, "") === "" ? "Enter the bucket." : "";

  // a saved read-only password counts only for the kind it was entered for
  const hasSavedReadOnlyPassword = (savedState?.hasReadOnlyPassword ?? false) && savedState?.readOnlyPasswordKind === formValues.kind;

  // a connection created here gets its first console once the form is done with it
  const openPendingConsole = async () => {
    const createdProfile = profileAwaitingConsole.current;
    profileAwaitingConsole.current = undefined;
    if (createdProfile) await openFirstConsole(createdProfile);
  };
  const closeForm = () => {
    onClose();
    void openPendingConsole();
  };

  const save = async () => {
    if (saving) return;
    if (!isReadOnlyView && redisIndexProblem) { setErrorMessage(redisIndexProblem); return; }
    if (!isReadOnlyView && formValues.aiAccess && aiAccessNeedsReadOnlyUser(formValues)) {
      setErrorMessage(aiAccessTexts(formValues.kind).needsUser);
      return;
    }
    // with access off its fields are hidden, so what was typed there is not saved and the stored user stays
    const storedProfileOfKind = [editedProfile ?? request.duplicateOf].find((profile) => profile?.kind === formValues.kind);
    const storedReadOnlyUser = storedProfileOfKind?.readOnlyUser ?? "";
    const valuesToSave: FormValues = formValues.aiAccess ? formValues : {
      ...formValues, aiUsesMainUser: storedReadOnlyUser === "", readOnlyUser: storedReadOnlyUser, readOnlyPassword: "", removeReadOnlyPassword: false,
    };
    setSaving(true);
    setErrorMessage("");
    const wantedAiAccess = effectiveAiAccess(formValues, formValues.aiAccess);
    const passwordChange = readOnlyPasswordChange({
      ...valuesToSave,
      readOnlyUser: chosenReadOnlyUser(valuesToSave),
      isShared: isReadOnlyView,
      hasSavedPassword: savedState?.hasReadOnlyPassword ?? false,
      savedKind: savedState?.readOnlyPasswordKind,
    });
    let currentState = savedState;
    const remember = (nextState: SavedState) => {
      currentState = nextState;
      setSavedState(nextState);
    };
    const readOnlyUser = chosenReadOnlyUser(valuesToSave);
    const { host, port } = buildSubmission(valuesToSave, isEditing);
    const needsCheck = readOnlyUserNeedsCheck(
      { host, port, readOnlyUser },
      storedProfileOfKind && { host: storedProfileOfKind.host, port: storedProfileOfKind.port, readOnlyUser: storedReadOnlyUser },
      savedState?.aiAccess ?? false, passwordChange !== undefined,
    );
    const savedConnection = (): SavedState => {
      if (!currentState) throw new Error("the connection is not saved yet");
      return currentState;
    };
    const performStep = async (step: SaveStep): Promise<void> => {
      if (step === "saveProfile") {
        const profileSubmission = buildSubmission(valuesToSave, currentState !== undefined);
        const storedProfile = currentState
          ? await updateConnection(currentState.profileId, profileSubmission)
          : await createConnection(profileSubmission);
        if (!currentState) profileAwaitingConsole.current = storedProfile;
        setEditedProfile(storedProfile);
        remember({
          ...savedStateOf(storedProfile),
          aiAccess: currentState?.aiAccess ?? false,
          // the server stops reporting a password once the user is cleared; it stays until the password step deletes it
          hasReadOnlyPassword: storedProfile.hasReadOnlyPassword || (currentState?.hasReadOnlyPassword ?? false),
          readOnlyPasswordKind: currentState?.hasReadOnlyPassword ? currentState.readOnlyPasswordKind : storedProfile.kind,
        });
      } else if (step === "savePassword" && passwordChange !== undefined) {
        await setReadOnlyPassword(savedConnection().profileId, passwordChange);
        remember({ ...savedConnection(), hasReadOnlyPassword: passwordChange !== "", readOnlyPasswordKind: formValues.kind });
        setFormValues((previousValues) => ({ ...previousValues, readOnlyPassword: "", removeReadOnlyPassword: false }));
      } else if (step === "disableAccess" || step === "enableAccess") {
        const enabled = step === "enableAccess";
        if (enabled && needsCheck) {
          const warning = readOnlyUserWarning(readOnlyUser, await checkReadOnlyUser(savedConnection().profileId));
          if (warning && !(await confirmDialog({ ...warning, confirmLabel: "Turn on anyway", cancelLabel: "Keep AI access off", destructive: true }))) {
            throw new Error("AI access is off until you choose another read-only user.");
          }
        }
        await setAiAccess(savedConnection().profileId, enabled);
        remember({ ...savedConnection(), aiAccess: enabled });
      }
    };
    const outcome = await runSavePlan(planSave({
      isShared: isReadOnlyView,
      savedAiAccess: savedState?.aiAccess ?? false,
      wantedAiAccess,
      readOnlyPassword: passwordChange,
      needsCheck,
    }), performStep);
    let failureMessage = outcome.unsavedSteps.length > 0 ? describeSaveFailure(outcome, describeError(outcome.failure), formValues.kind) : "";
    if (outcome.savedSteps.length > 0) {
      try {
        await reloadProfiles();
      } catch (requestError) {
        failureMessage ||= `Saved, but the connection list could not be reloaded: ${describeError(requestError)}`;
      }
    }
    if (failureMessage) {
      setErrorMessage(failureMessage);
      setSaving(false);
      return;
    }
    onClose();
    await openPendingConsole();
  };

  const runTest = async () => {
    if (redisIndexProblem) { setErrorMessage(redisIndexProblem); return; }
    setTesting(true);
    setErrorMessage("");
    setTestResult(null);
    setReadOnlyTestResult(null);
    const savedId = editedProfile ? { id: editedProfile.id } : {};
    const runOneTest = (testSubmission: TestSubmission): Promise<ConnectionTestResult> =>
      testConnection(testSubmission).catch((requestError: unknown) => ({ ok: false, message: describeError(requestError) }));
    const readOnlyUser = chosenReadOnlyUser(formValues);
    const typedReadOnlyPassword = readOnlyPasswordChange({
      ...formValues, readOnlyUser, isShared: isReadOnlyView,
      hasSavedPassword: savedState?.hasReadOnlyPassword ?? false, savedKind: savedState?.readOnlyPasswordKind,
    });
    const [mainResult, readOnlyResult] = await Promise.all([
      runOneTest({ ...buildSubmission(formValues, isEditing), ...savedId }),
      formValues.aiAccess && readOnlyUser !== ""
        ? runOneTest({
          ...buildInput(formValues), ...savedId, asReadOnlyUser: true,
          ...(typedReadOnlyPassword === undefined ? {} : { password: typedReadOnlyPassword }),
        })
        : null,
    ]);
    setTestResult(mainResult);
    setReadOnlyTestResult(readOnlyResult);
    setTesting(false);
  };

  const title = isReadOnlyView
    ? `${editedProfile.name} (team connection, read-only)`
    : isEditing ? `Edit ${editedProfile.name}` : "New connection";

  return (
    <Modal title={title} onClose={closeForm} wide>
      <form
        data-testid="connection-form"
        onSubmit={(submitEvent) => { submitEvent.preventDefault(); void save(); }}
      >
        {/* only the fields scroll, so Save stays reachable */}
        <div class={`-mx-1 flex min-w-0 flex-col gap-4 overflow-y-auto px-1 pb-1 ${readOnlyTestResult && !testing ? "max-h-[calc(100vh-380px)]" : testing || testResult || errorMessage ? "max-h-[calc(100vh-310px)]" : "max-h-[calc(100vh-190px)]"}`}>
        {/* not around AI access: a team connection's password and switch stay usable */}
        <fieldset disabled={isReadOnlyView || saving} class="flex min-w-0 shrink-0 flex-col gap-4">
          <div class="grid grid-cols-4 gap-2.5" role="radiogroup" aria-label="Database">
            {ENGINE_KINDS.map((kind) => {
              const { icon: Icon, label, tone } = ENGINES[kind];
              return (
                <label key={kind} class="choice-card flex cursor-pointer items-center gap-3 rounded-lg border border-line bg-panel p-2.5 transition-colors">
                  <input
                    type="radio" name="kind" class="sr-only" value={kind} checked={formValues.kind === kind}
                    onChange={() => changeKind(kind)}
                  />
                  <span class={`flex h-8 w-8 shrink-0 items-center justify-center rounded-lg ${tone}`}><Icon size={18} /></span>
                  <span class="min-w-0 truncate font-medium">{label}</span>
                </label>
              );
            })}
          </div>

          {!isEditing && (
            <div>
              <div class="relative flex items-center">
                <Link2 size={14} class="pointer-events-none absolute left-2.5 text-fg-muted" />
                <input
                  autoCapitalize="off" autoCorrect="off" spellcheck={false} autoComplete="off"
                  name="connectionUrl" aria-label="Connection URL" class={`${INPUT_CLASS} !pl-8`} value=""
                  placeholder={`Have ${isS3 ? "an s3" : isRedis ? "a redis" : formValues.kind === "clickhouse" ? "a clickhouse" : "a postgres"}:// URL? Paste it to fill in the fields`}
                  onInput={(inputEvent) => {
                    const input = inputEvent.currentTarget;
                    const applied = applyConnectionUrl(input.value);
                    setUrlProblem(applied || input.value === "" ? "" : "That is not a Postgres, ClickHouse, Redis or S3 URL.");
                    // the URL can hold a password
                    if (applied) input.value = "";
                  }}
                />
              </div>
              <button
                type="button" class="mt-1 text-[12px] text-link hover:underline" data-testid="import-several"
                onClick={() => { closeForm(); importUrlsOpen.value = true; }}
              >Have several? Import a list</button>
              {urlProblem && <p class="m-0 mt-1 text-[12px] text-warning" data-testid="url-problem">{urlProblem}</p>}
            </div>
          )}

          <div class="grid grid-cols-6 gap-3">
            <div class="col-span-6">
              <Field label="Name">
                <input
                  autoCapitalize="off" autoCorrect="off" spellcheck={false}
                  name="name" autoFocus class={INPUT_CLASS} value={formValues.name} placeholder="How it shows in the sidebar"
                  onInput={(inputEvent) => setValue("name", inputEvent.currentTarget.value)}
                />
              </Field>
            </div>
            {isS3 && (
              <>
                <div class="col-span-6">
                  <Field label="Bucket and folder">
                    <input
                      autoCapitalize="off" autoCorrect="off" spellcheck={false}
                      name="database" class={INPUT_CLASS} value={formValues.database} placeholder="my-bucket/backups/scraping"
                      onInput={(inputEvent) => {
                        if (!applyConnectionUrl(inputEvent.currentTarget.value)) setValue("database", inputEvent.currentTarget.value);
                      }}
                    />
                  </Field>
                </div>
                <div class="col-span-3">
                  <Field label="AWS profile (optional)">
                    <input
                      autoCapitalize="off" autoCorrect="off" spellcheck={false}
                      name="awsProfile" class={INPUT_CLASS} value={formValues.awsProfile} placeholder="your default AWS login"
                      onInput={(inputEvent) => setValue("awsProfile", inputEvent.currentTarget.value)}
                    />
                  </Field>
                </div>
                <div class="col-span-3">
                  <Field label="Region (optional)">
                    <input
                      autoCapitalize="off" autoCorrect="off" spellcheck={false}
                      name="region" class={INPUT_CLASS} value={formValues.region} placeholder="found automatically"
                      onInput={(inputEvent) => setValue("region", inputEvent.currentTarget.value)}
                    />
                  </Field>
                </div>
                <div class="col-span-3">
                  <Field label="Access key ID (optional)">
                    <input
                      autoCapitalize="off" autoCorrect="off" spellcheck={false}
                      name="user" class={INPUT_CLASS} value={formValues.user}
                      onInput={(inputEvent) => setValue("user", inputEvent.currentTarget.value)}
                    />
                  </Field>
                </div>
                <div class="relative col-span-3">
                  <Field label="Secret access key (optional)">
                    <input
                      autoCapitalize="off" autoCorrect="off" spellcheck={false}
                      name="password" {...(passwordVisible ? { type: "text" as const } : { type: "password" as const })} class={`${INPUT_CLASS} !pr-8`} autoComplete="off"
                      value={formValues.password} disabled={formValues.removePassword}
                      placeholder={savedState?.hasPassword ? "saved" : ""}
                      onInput={(inputEvent) => setValue("password", inputEvent.currentTarget.value)}
                    />
                  </Field>
                  <button
                    type="button" class="btn absolute bottom-[5px] right-1 !p-1 text-fg-muted" aria-pressed={passwordVisible}
                    aria-label={passwordVisible ? "Hide secret" : "Show secret"} title={passwordVisible ? "Hide secret" : "Show secret"}
                    onClick={() => void togglePassword()}
                  >{passwordVisible ? <EyeOff size={13} /> : <Eye size={13} />}</button>
                </div>
                <div class="col-span-6 -mt-1 flex items-start justify-between gap-3 text-[12px] text-fg-muted">
                  <span>Without an access key, dbpad uses the AWS login of {thisComputer} (the profile above, or the default one). A secret is saved in your {passwordStoreName}.</span>
                  {isEditing && !isReadOnlyView && (
                    <label class="flex shrink-0 items-center gap-1.5">
                      <input
                        type="checkbox" name="removePassword" checked={formValues.removePassword}
                        onChange={(changeEvent) => setValue("removePassword", changeEvent.currentTarget.checked)}
                      />
                      Remove saved secret
                    </label>
                  )}
                </div>
                <div class="col-span-4">
                  <Field label="Custom endpoint (optional)">
                    <input
                      autoCapitalize="off" autoCorrect="off" spellcheck={false}
                      name="host" class={INPUT_CLASS} value={formValues.host} placeholder="only for S3-compatible stores such as MinIO"
                      onInput={(inputEvent) => setValue("host", inputEvent.currentTarget.value)}
                    />
                  </Field>
                </div>
                <div class="col-span-2">
                  <Field label="Port">
                    <input
                      autoCapitalize="off" autoCorrect="off" spellcheck={false}
                      name="port" class={INPUT_CLASS} inputMode="numeric" value={formValues.portText} disabled={formValues.host.trim() === ""}
                      onInput={(inputEvent) => setValue("portText", inputEvent.currentTarget.value)}
                    />
                  </Field>
                </div>
              </>
            )}
            {!isS3 && (
            <>
            <div class="col-span-4">
              <Field label="Host">
                <input
                  autoCapitalize="off" autoCorrect="off" spellcheck={false}
                  name="host" class={INPUT_CLASS} value={formValues.host} placeholder="localhost"
                  onInput={(inputEvent) => {
                    if (!applyConnectionUrl(inputEvent.currentTarget.value)) setValue("host", inputEvent.currentTarget.value);
                  }}
                />
              </Field>
            </div>
            <div class="col-span-2">
              <Field label="Port">
                <input
                  autoCapitalize="off" autoCorrect="off" spellcheck={false}
                  name="port" class={INPUT_CLASS} inputMode="numeric" value={formValues.portText} placeholder={portPlaceholder}
                  onInput={(inputEvent) => setValue("portText", inputEvent.currentTarget.value)}
                />
              </Field>
            </div>
            <div class="col-span-2">
              <Field label={isRedis ? "Database index" : "Database"}>
                <input
                  autoCapitalize="off" autoCorrect="off" spellcheck={false}
                  name="database" class={INPUT_CLASS} value={formValues.database}
                  {...(isRedis ? { inputMode: "numeric" as const, placeholder: "0" } : {})}
                  onInput={(inputEvent) => setValue("database", inputEvent.currentTarget.value)}
                />
              </Field>
            </div>
            <div class="col-span-2">
              <Field label={isRedis ? "User (optional)" : "User"}>
                <input
                  autoCapitalize="off" autoCorrect="off" spellcheck={false}
                  name="user" class={INPUT_CLASS} value={formValues.user}
                  onInput={(inputEvent) => setValue("user", inputEvent.currentTarget.value)}
                />
              </Field>
            </div>
            <div class="relative col-span-2">
              <Field label={isRedis ? "Password (optional)" : "Password"}>
                <input
                  autoCapitalize="off" autoCorrect="off" spellcheck={false}
                  name="password" {...(passwordVisible ? { type: "text" as const } : { type: "password" as const })} class={`${INPUT_CLASS} !pr-8`} autoComplete="off"
                  value={formValues.password}
                  disabled={formValues.removePassword}
                  placeholder={savedState?.hasPassword ? "saved" : ""}
                  onInput={(inputEvent) => setValue("password", inputEvent.currentTarget.value)}
                />
              </Field>
              <button
                type="button" class="btn absolute bottom-[5px] right-1 !p-1 text-fg-muted" aria-pressed={passwordVisible}
                aria-label={passwordVisible ? "Hide password" : "Show password"} title={passwordVisible ? "Hide password" : "Show password"}
                onClick={() => void togglePassword()}
              >{passwordVisible ? <EyeOff size={13} /> : <Eye size={13} />}</button>
            </div>
            <div class="col-span-6 -mt-1 flex items-center justify-between gap-3 text-[12px] text-fg-muted">
              <span>Passwords are saved in your {passwordStoreName}, never in a file.</span>
              {isEditing && !isReadOnlyView && (
                <label class="flex items-center gap-1.5">
                  <input
                    type="checkbox" name="removePassword" checked={formValues.removePassword}
                    onChange={(changeEvent) => setValue("removePassword", changeEvent.currentTarget.checked)}
                  />
                  Remove saved password
                </label>
              )}
            </div>
            </>
            )}
          </div>

          <div class="grid grid-cols-2 gap-x-6 gap-y-3 border-t border-line pt-4">
            <ChoiceBar
              label="Environment" name="environment" value={formValues.prod ? "prod" : formValues.environment}
              options={[{ value: "prod", label: "Production", danger: true }, { value: "dev", label: "Development" }, { value: "local", label: "Local" }]}
              onChange={(chosenSection) => {
                setProduction(chosenSection === "prod");
                if (chosenSection !== "prod") setValue("environment", chosenSection);
              }}
            />
            <div class="flex flex-col gap-1">
              <span class="text-fg-muted">Colour</span>
              <div class="flex h-[30px] items-center gap-2">
                <button
                  type="button" aria-label="No colour" title="No colour" aria-pressed={formValues.color === ""}
                  class={`flex h-5 w-5 items-center justify-center rounded-full border bg-bg-0 ${formValues.color === "" ? "border-fg" : "border-control"}`}
                  onClick={() => setValue("color", "")}
                ><X size={10} class="text-fg-muted" /></button>
                {COLOR_SWATCHES.map((swatchColor) => (
                  <button
                    key={swatchColor} type="button" aria-label={`Colour ${swatchColor}`} data-color={swatchColor} aria-pressed={formValues.color === swatchColor}
                    class={`flex h-5 w-5 items-center justify-center rounded-full border-2 ${formValues.color === swatchColor ? "border-fg" : "border-transparent"}`}
                    style={{ backgroundColor: swatchColor }}
                    onClick={() => setValue("color", swatchColor)}
                  >
                    {formValues.color === swatchColor && <Check size={10} class="text-white" />}
                  </button>
                ))}
              </div>
            </div>
            {!isS3 && (
              <SwitchRow
                name="readOnly" label="Read-only" hint="Blocks edits and writes from dbpad" checked={formValues.readOnly}
                onChange={(checked) => setValue("readOnly", checked)}
              />
            )}
            {(!isS3 || formValues.host.trim() !== "") && (
              <SwitchRow
                name="tls" label="Require TLS" hint="Refuses to connect without encryption" checked={formValues.tls}
                onChange={(checked) => setValue("tls", checked)}
              />
            )}
            {isS3 && (
              <div class="col-span-2">
                <ChoiceBar
                  label="Query engine" name="engine" value={formValues.engine}
                  hint="DuckDB downloads its S3 extension the first time it is used."
                  options={[{ value: "", label: "DuckDB (recommended)" }, { value: "dbpad", label: "dbpad engine (experimental)" }]}
                  onChange={(engine) => setValue("engine", engine)}
                />
              </div>
            )}
            {formValues.kind === "clickhouse" && (
              <div class="col-span-2">
                <ChoiceBar
                  label="Protocol" name="protocol" value={formValues.protocol} hint="Native resets the tab session after any error."
                  options={[{ value: "http", label: "HTTP (recommended)" }, { value: "native", label: "Native" }]}
                  onChange={(protocol) => setValue("protocol", protocol)}
                />
              </div>
            )}
          </div>

          {formValues.prod && (
            <p class="m-0 flex items-center gap-2 rounded-lg bg-danger/10 px-3 py-2 text-danger" data-testid="prod-warning">
              <AlertTriangle size={14} class="shrink-0" />
              {isS3 ? "Production: dbpad only ever reads from S3."
                : formValues.readOnly ? "Production, read-only: dbpad blocks edits and writes." : "Production and writable: commits need extra confirmation."}
            </p>
          )}
        </fieldset>
        <AiAccessSection
          kind={formValues.kind}
          usesAwsProfile={isS3 && formValues.awsProfile.trim() !== ""}
          aiUsesMainUser={formValues.aiUsesMainUser}
          readOnlyUser={formValues.readOnlyUser}
          readOnlyPassword={formValues.readOnlyPassword}
          removeReadOnlyPassword={formValues.removeReadOnlyPassword}
          hasSavedPassword={hasSavedReadOnlyPassword}
          aiAccess={isReadOnlyView ? effectiveAiAccess(formValues, formValues.aiAccess) : formValues.aiAccess}
          needsReadOnlyUser={aiAccessNeedsReadOnlyUser(formValues)}
          prod={formValues.prod}
          isShared={isReadOnlyView}
          saving={saving}
          onAiUsesMainUser={(aiUsesMainUser) => setValue("aiUsesMainUser", aiUsesMainUser)}
          onReadOnlyUser={(readOnlyUser) => setValue("readOnlyUser", readOnlyUser)}
          onReadOnlyPassword={(readOnlyPassword) => setValue("readOnlyPassword", readOnlyPassword)}
          onRemoveReadOnlyPassword={(removeReadOnlyPassword) => setValue("removeReadOnlyPassword", removeReadOnlyPassword)}
          onAiAccess={(aiAccess) => setValue("aiAccess", aiAccess)}
        />
        </div>

        {testing && <TestLine state="running" text="Connecting…" testId="test-result" />}
        {!testing && testResult && (
          <TestLine
            state={testResult.ok ? "connected" : "failed"} testId="test-result" warning={testResult.ok ? testResult.warning : undefined}
            text={`${readOnlyTestResult ? "Main user: " : ""}${testResult.ok
              ? `${readOnlyTestResult ? "connected" : "Connected"} in ${testResult.latencyMs} ms · ${testResult.serverVersion}` : testResult.message}`}
          />
        )}
        {!testing && readOnlyTestResult && (
          <TestLine
            state={readOnlyTestResult.ok ? "connected" : "failed"} testId="read-only-test-result"
            {...describeReadOnlyTest(formValues.kind, readOnlyTestResult)}
          />
        )}
        {errorMessage && <p class="m-0 mt-3 text-danger" role="alert" data-testid="form-error">{errorMessage}</p>}

        <div class="mt-4 flex items-center justify-end gap-2">
          <button type="button" class="btn-secondary" disabled={testing || saving} onClick={() => void runTest()}>Test connection</button>
          {editedProfile && (
            <button
              type="button" class="btn-secondary" title="Copies the saved connection" data-testid="copy-url"
              onClick={() => void copyConnectionUrl(editedProfile, savedState?.hasPassword ?? false).then(setCopied)}
            >{copied ? "Copied" : savedState?.hasPassword ? "Copy URL with password" : "Copy URL"}</button>
          )}
          <span class="flex-1" />
          <button type="button" class="btn-secondary" onClick={closeForm}>{isReadOnlyView ? "Close" : "Cancel"}</button>
          <button type="submit" class="btn-primary" disabled={saving}>{isReadOnlyView ? "Save AI access" : isEditing ? "Save changes" : "Save connection"}</button>
        </div>
      </form>
    </Modal>
  );
}
