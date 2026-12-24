import type { Profile, ProfileSubmission } from "../types";
import { defaultPort, parseConnectionUrl, type ConnectionUrlFields } from "./connectionUrl";

export interface ImportLine {
  /** What the list shows; never the URL itself, which can hold a password. */
  label: string;
  submission?: ProfileSubmission;
  problem?: string;
}

const URL_IN_LINE = /[a-z][a-z0-9]*:\/\/[^\s"'`]+/i;
const LINE_NAME = /^\s*(?:export\s+)?([\w. -]+?)\s*[=:]\s*["'`]?[a-z][a-z0-9]*:\/\//i;
const LOOKS_PRODUCTION = /(^|[^a-z])prod(uction)?([^a-z]|$)/i;

type Target = Pick<Profile, "kind" | "host" | "port" | "database" | "user">;
const sameTarget = (left: Target, right: Target) => left.kind === right.kind && left.host.toLowerCase() === right.host.toLowerCase()
  && left.port === right.port && left.database === right.database && left.user === right.user;

export function submissionFromUrl(fields: ConnectionUrlFields, name: string): ProfileSubmission {
  const isLocal = ["localhost", "127.0.0.1", "::1"].includes(fields.host);
  const isProduction = fields.environment === "prod" || (fields.environment === undefined && !isLocal && LOOKS_PRODUCTION.test(`${name} ${fields.host}`));
  return {
    name, kind: fields.kind, host: fields.host, database: fields.database, user: fields.user, tls: fields.tls,
    port: fields.portText ? Number(fields.portText) : defaultPort(fields.kind, fields.protocol ?? "http", fields.tls),
    ...(fields.protocol ? { protocol: fields.protocol } : {}),
    prod: isProduction, readOnly: isProduction,
    environment: fields.environment === "local" || (fields.environment === undefined && isLocal) ? "local" : "dev",
    ...(fields.password ? { password: fields.password } : {}),
  };
}

/** Reads one connection per line: a bare URL, or `NAME=url` as in a .env file. Blank and `#` lines are skipped. */
export function parseImportList(text: string, existing: readonly Profile[]): ImportLine[] {
  const takenNames = new Set(existing.map((profile) => profile.name.toLowerCase()));
  const known: Target[] = [...existing];
  const uniqueName = (wanted: string) => {
    let name = wanted;
    for (let suffix = 2; takenNames.has(name.toLowerCase()); suffix++) name = `${wanted} ${suffix}`;
    return name;
  };
  return text.split("\n").flatMap((line, index): ImportLine[] => {
    if (/^\s*(#|$)/.test(line)) return [];
    const urlText = URL_IN_LINE.exec(line)?.[0];
    const fields = urlText ? parseConnectionUrl(urlText) : undefined;
    if (!fields) return [{ label: `Line ${index + 1}`, problem: "Not a Postgres, ClickHouse, Redis or S3 URL" }];
    const wanted = fields.name || LINE_NAME.exec(line)?.[1] || (fields.kind === "redis"
      ? [fields.host, fields.database].filter(Boolean).join("/") : [fields.database, fields.host].filter(Boolean).join(" @ "));
    const submission = submissionFromUrl(fields, uniqueName(wanted));
    if (submission.kind === "s3") submission.readOnly = true;
    else if (submission.port > 65535 || submission.port < 1) return [{ label: wanted, problem: "The port is not valid" }];
    if (submission.kind === "redis" && !/^\d*$/.test(submission.database)) return [{ label: wanted, problem: "A Redis database is a number" }];
    if (known.some((target) => sameTarget(target, submission))) return [{ label: wanted, problem: "You already have this connection" }];
    known.push(submission);
    takenNames.add(submission.name.toLowerCase());
    return [{ label: submission.name, submission }];
  });
}
