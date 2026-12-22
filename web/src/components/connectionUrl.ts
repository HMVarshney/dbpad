import type { ProfileInput } from "../types";

type ConnectionKind = ProfileInput["kind"];

/** The form fields a pasted connection URL fills in. */
export interface ConnectionUrlFields {
  kind: ConnectionKind;
  host: string;
  portText: string;
  user: string;
  password: string;
  database: string;
  tls: boolean;
}

const KIND_BY_SCHEME: Record<string, { kind: ConnectionKind; tls: boolean }> = {
  "redis:": { kind: "redis", tls: false },
  "rediss:": { kind: "redis", tls: true },
  "postgres:": { kind: "postgres", tls: false },
  "postgresql:": { kind: "postgres", tls: false },
};

/**
 * Splits a pasted connection URL (`redis://user:pass@host:6379/2`, `rediss://…` = TLS,
 * `postgres://user@host:5432/app?sslmode=require`) into form fields; `undefined` when the text is not one.
 */
export function parseConnectionUrl(text: string): ConnectionUrlFields | undefined {
  const trimmedText = text.trim();
  if (!/^[a-z]+:\/\//i.test(trimmedText)) return undefined;
  let parsedUrl: URL;
  try {
    parsedUrl = new URL(trimmedText);
  } catch {
    return undefined;
  }
  const schemeInfo = KIND_BY_SCHEME[parsedUrl.protocol.toLowerCase()];
  if (!schemeInfo || parsedUrl.hostname === "") return undefined;
  const pathDatabase = decodeURIComponent(parsedUrl.pathname.replace(/^\//, ""));
  const queryDatabase = parsedUrl.searchParams.get("db") ?? "";
  const sslMode = parsedUrl.searchParams.get("sslmode") ?? "";
  return {
    kind: schemeInfo.kind,
    host: parsedUrl.hostname.replace(/^\[|\]$/g, ""),
    portText: parsedUrl.port,
    user: decodeURIComponent(parsedUrl.username),
    password: decodeURIComponent(parsedUrl.password),
    database: pathDatabase || queryDatabase,
    tls: schemeInfo.tls || ["require", "verify-ca", "verify-full"].includes(sslMode),
  };
}
