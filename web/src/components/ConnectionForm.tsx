import { parseConnectionUrl } from "./connectionUrl";
import type { ComponentChildren } from "preact";
import { useState } from "preact/hooks";
import { AlertTriangle, Check, X } from "lucide-preact";
import { connectionSectionOf } from "./explorer/flatten";
import type { ConnectionEnvironment, ConnectionTestResult, Profile, ProfileInput, ProfileSubmission } from "../types";
import {
  createConnection, testConnection, updateConnection, type ConnectionFormRequest,
} from "../state/profiles";
import { Modal } from "./Modal";

const COLOR_SWATCHES = ["#ef4444", "#f59e0b", "#22c55e", "#06b6d4", "#4c8dff", "#a855f7"];

type ConnectionKind = ProfileInput["kind"];
type ClickHouseProtocol = "http" | "native";

/** The port the server will use when the field is left empty. */
export function defaultPort(kind: ConnectionKind, protocol: ClickHouseProtocol, tls: boolean): number {
  if (kind === "postgres") return 5432;
  if (kind === "redis") return 6379;
  if (protocol === "native") return tls ? 9440 : 9000;
  return tls ? 8443 : 8123;
}

interface FormValues {
  name: string;
  kind: ConnectionKind;
  host: string;
  portText: string;
  database: string;
  user: string;
  password: string;
  removePassword: boolean;
  tls: boolean;
  protocol: ClickHouseProtocol;
  prod: boolean;
  readOnly: boolean;
  color: string;
  environment: ConnectionEnvironment;
}

function initialValues(request: ConnectionFormRequest): FormValues {
  const source = request.profile ?? request.duplicateOf;
  if (!source) {
    return {
      name: "", kind: "postgres", host: "", portText: "", database: "", user: "", password: "",
      removePassword: false, tls: false, protocol: "http", prod: false, readOnly: false, color: "", environment: "dev",
    };
  }
  return {
    name: request.duplicateOf ? `${source.name} copy` : source.name,
    kind: source.kind,
    host: source.host,
    portText: String(source.port),
    database: source.database,
    user: source.user,
    password: "",
    removePassword: false,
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

const INPUT_CLASS = "w-full rounded border border-control bg-field px-2 py-1 outline-none focus:border-accent focus:ring-1 focus:ring-accent disabled:opacity-60";

function Field({ label, children }: { label: string; children: ComponentChildren }) {
  return (
    <label class="flex flex-col gap-1">
      <span class="text-fg-muted">{label}</span>
      {children}
    </label>
  );
}

interface ConnectionFormProps {
  request: ConnectionFormRequest;
  onClose: () => void;
}

export function ConnectionForm({ request, onClose }: ConnectionFormProps) {
  const editedProfile: Profile | undefined = request.profile;
  const isEditing = editedProfile !== undefined;
  const isReadOnlyView = editedProfile?.origin === "shared";
  const [formValues, setFormValues] = useState<FormValues>(() => initialValues(request));
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [testResult, setTestResult] = useState<ConnectionTestResult | null>(null);

  const setValue = <FieldName extends keyof FormValues>(fieldName: FieldName, fieldValue: FormValues[FieldName]) => {
    setFormValues((previousValues) => ({ ...previousValues, [fieldName]: fieldValue }));
    setTestResult(null);
  };

  // A pasted connection URL (redis://host:6379/2, rediss://, postgres://…) fills kind, host, port, user, password,
  // database and TLS instead of ending up in Host, where it would fail as "no such host".
  const applyHostInput = (hostText: string) => {
    const urlFields = parseConnectionUrl(hostText);
    if (!urlFields) {
      setValue("host", hostText);
      return;
    }
    setFormValues((previousValues) => ({
      ...previousValues,
      kind: urlFields.kind,
      host: urlFields.host,
      portText: urlFields.portText,
      user: urlFields.user || previousValues.user,
      password: urlFields.password || previousValues.password,
      database: urlFields.database || (urlFields.kind === previousValues.kind ? previousValues.database : ""),
      tls: urlFields.tls,
    }));
    setTestResult(null);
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
  const portPlaceholder = String(defaultPort(formValues.kind, formValues.protocol, formValues.tls));
  const describeError = (requestError: unknown) => (requestError instanceof Error ? requestError.message : String(requestError));

  const redisIndexProblem = isRedis && !/^\d*$/.test(formValues.database.trim())
    ? "The database index must be a whole number (0, 1, 2, …)." : "";

  const save = async () => {
    if (isReadOnlyView) return;
    if (redisIndexProblem) { setErrorMessage(redisIndexProblem); return; }
    setSaving(true);
    setErrorMessage("");
    try {
      const profileSubmission = buildSubmission(formValues, isEditing);
      if (editedProfile) await updateConnection(editedProfile.id, profileSubmission);
      else await createConnection(profileSubmission);
      onClose();
    } catch (requestError) {
      setErrorMessage(describeError(requestError));
      setSaving(false);
    }
  };

  const runTest = async () => {
    if (redisIndexProblem) { setErrorMessage(redisIndexProblem); return; }
    setTesting(true);
    setErrorMessage("");
    setTestResult(null);
    try {
      const testSubmission = { ...buildSubmission(formValues, isEditing), ...(editedProfile ? { id: editedProfile.id } : {}) };
      setTestResult(await testConnection(testSubmission));
    } catch (requestError) {
      setTestResult({ ok: false, message: describeError(requestError) });
    } finally {
      setTesting(false);
    }
  };

  const title = isReadOnlyView
    ? `${editedProfile.name} (team connection, read-only)`
    : isEditing ? `Edit ${editedProfile.name}` : "New connection";

  return (
    <Modal title={title} onClose={onClose} wide>
      <form
        data-testid="connection-form"
        onSubmit={(submitEvent) => { submitEvent.preventDefault(); void save(); }}
      >
        <fieldset disabled={isReadOnlyView || saving} class="grid grid-cols-2 gap-x-3 gap-y-2">
          <Field label="Name">
            <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
              name="name" autoFocus class={INPUT_CLASS} value={formValues.name}
              onInput={(inputEvent) => setValue("name", inputEvent.currentTarget.value)}
            />
          </Field>
          <Field label="Kind">
            <select
              name="kind" class={INPUT_CLASS} value={formValues.kind}
              onChange={(changeEvent) => {
                const chosenKind = changeEvent.currentTarget.value;
                setValue("kind", chosenKind === "clickhouse" ? "clickhouse" : chosenKind === "redis" ? "redis" : "postgres");
              }}
            >
              <option value="postgres">Postgres</option>
              <option value="clickhouse">ClickHouse</option>
              <option value="redis">Redis</option>
            </select>
          </Field>
          <Field label="Host">
            <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
              name="host" class={INPUT_CLASS} value={formValues.host}
              placeholder="host, or paste a redis:// / postgres:// URL"
              onInput={(inputEvent) => applyHostInput(inputEvent.currentTarget.value)}
            />
          </Field>
          <Field label="Port">
            <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
              name="port" class={INPUT_CLASS} inputMode="numeric" value={formValues.portText} placeholder={portPlaceholder}
              onInput={(inputEvent) => setValue("portText", inputEvent.currentTarget.value)}
            />
          </Field>
          <Field label={isRedis ? "Database index" : "Database"}>
            <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
              name="database" class={INPUT_CLASS} value={formValues.database}
              {...(isRedis ? { inputMode: "numeric" as const, placeholder: "0" } : {})}
              onInput={(inputEvent) => setValue("database", inputEvent.currentTarget.value)}
            />
          </Field>
          <Field label={isRedis ? "User (ACL, optional)" : "User"}>
            <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
              name="user" class={INPUT_CLASS} value={formValues.user}
              onInput={(inputEvent) => setValue("user", inputEvent.currentTarget.value)}
            />
          </Field>
          <div class="flex flex-col gap-1">
            <Field label={isRedis ? "Password (optional)" : "Password"}>
              <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
                name="password" type="password" class={INPUT_CLASS} autoComplete="off"
                value={formValues.password}
                disabled={formValues.removePassword}
                placeholder={isEditing ? "unchanged" : ""}
                onInput={(inputEvent) => setValue("password", inputEvent.currentTarget.value)}
              />
            </Field>
            {isEditing && !isReadOnlyView && (
              <label class="flex items-center gap-1 text-fg-muted">
                <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
                  type="checkbox" name="removePassword" checked={formValues.removePassword}
                  onChange={(changeEvent) => setValue("removePassword", changeEvent.currentTarget.checked)}
                />
                Remove saved password
              </label>
            )}
          </div>
          <Field label="Section">
            <select
              name="environment" class={INPUT_CLASS} value={formValues.prod ? "prod" : formValues.environment}
              onChange={(changeEvent) => {
                const chosenSection = changeEvent.currentTarget.value;
                if (chosenSection === "prod") { setProduction(true); return; }
                setProduction(false);
                setValue("environment", chosenSection === "local" ? "local" : "dev");
              }}
            >
              <option value="prod">Prod</option>
              <option value="dev">Dev</option>
              <option value="local">Local</option>
            </select>
          </Field>
          <div class="flex flex-col gap-1">
            <span class="text-fg-muted">Colour</span>
            <div class="flex items-center gap-1.5">
              <button
                type="button" aria-label="No colour" title="No colour"
                class={`h-5 w-5 rounded-full border ${formValues.color === "" ? "border-fg" : "border-line"} bg-bg-0`}
                onClick={() => setValue("color", "")}
              ><X size={10} class="mx-auto text-fg-muted" /></button>
              {COLOR_SWATCHES.map((swatchColor) => (
                <button
                  key={swatchColor} type="button" aria-label={`Colour ${swatchColor}`} data-color={swatchColor}
                  class={`h-5 w-5 rounded-full border-2 ${formValues.color === swatchColor ? "border-fg" : "border-transparent"}`}
                  style={{ backgroundColor: swatchColor }}
                  onClick={() => setValue("color", swatchColor)}
                >
                  {formValues.color === swatchColor && <Check size={10} class="mx-auto text-white" />}
                </button>
              ))}
            </div>
          </div>
          {formValues.kind === "clickhouse" && (
            <div class="col-span-2 flex flex-col gap-1">
              <Field label="Protocol">
                <select
                  name="protocol" class={INPUT_CLASS} value={formValues.protocol}
                  onChange={(changeEvent) => setValue("protocol", changeEvent.currentTarget.value === "native" ? "native" : "http")}
                >
                  <option value="http">HTTP (recommended)</option>
                  <option value="native">Native</option>
                </select>
              </Field>
              <span class="text-fg-muted">Native resets the tab session after any error.</span>
            </div>
          )}
          <div class="col-span-2 flex flex-wrap items-center gap-x-5 gap-y-1">
            <label class="flex items-center gap-1">
              <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
                type="checkbox" name="tls" checked={formValues.tls}
                onChange={(changeEvent) => setValue("tls", changeEvent.currentTarget.checked)}
              />
              TLS
            </label>
            <label class="flex items-center gap-1">
              <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
                type="checkbox" name="prod" checked={formValues.prod}
                onChange={(changeEvent) => setProduction(changeEvent.currentTarget.checked)}
              />
              Production
            </label>
            <label class="flex items-center gap-1">
              <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
                type="checkbox" name="readOnly" checked={formValues.readOnly}
                onChange={(changeEvent) => setValue("readOnly", changeEvent.currentTarget.checked)}
              />
              Read-only
            </label>
            {formValues.prod && (
              <span
                class="inline-flex items-center gap-1 rounded bg-dangerSolid px-1.5 py-0.5 text-[11px] font-semibold text-white"
                data-testid="prod-warning"
              >
                <AlertTriangle size={11} /> Production: commits need extra confirmation
              </span>
            )}
          </div>
        </fieldset>

        {testResult && (
          <p
            class={`mt-3 ${testResult.ok ? "text-success" : "text-danger"}`}
            data-testid="test-result"
          >
            {testResult.ok
              ? `✓ Connected — server ${testResult.serverVersion}, ${testResult.latencyMs} ms`
              : `✗ ${testResult.message}`}
          </p>
        )}
        {testResult?.ok && testResult.warning && (
          <p class="mt-1 text-warning" data-testid="test-warning">{testResult.warning}</p>
        )}
        {errorMessage && <p class="mt-3 text-danger" data-testid="form-error">{errorMessage}</p>}

        <div class="mt-4 flex items-center justify-end gap-2">
          <button type="button" class="btn-secondary" disabled={testing || saving} onClick={() => void runTest()}>
            {testing ? "Testing…" : "Test connection"}
          </button>
          <span class="flex-1" />
          <button type="button" class="btn-secondary" onClick={onClose}>{isReadOnlyView ? "Close" : "Cancel"}</button>
          {!isReadOnlyView && (
            <button type="submit" class="btn-primary" disabled={saving}>Save</button>
          )}
        </div>
      </form>
    </Modal>
  );
}
