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
  /** ClickHouse only. */
  protocol?: "http" | "native";
  /** From the URLs TablePlus copies. */
  name?: string;
  environment?: "prod" | "dev" | "local";
}

/** The port the server will use when the field is left empty. */
export function defaultPort(kind: ConnectionKind, protocol: "http" | "native", tls: boolean): number {
  if (kind === "postgres") return 5432;
  if (kind === "redis") return 6379;
  if (kind === "s3") return 0;
  if (protocol === "native") return tls ? 9440 : 9000;
  return tls ? 8443 : 8123;
}

const HTTP_PORTS = ["8123", "8443"];
const TABLEPLUS_REQUIRE_TLS = 2;

const KIND_BY_SCHEME: Record<string, { kind: ConnectionKind; tls: boolean }> = {
  "redis:": { kind: "redis", tls: false },
  "rediss:": { kind: "redis", tls: true },
  "postgres:": { kind: "postgres", tls: false },
  "postgresql:": { kind: "postgres", tls: false },
  "clickhouse:": { kind: "clickhouse", tls: false },
  "http:": { kind: "clickhouse", tls: false },
  "https:": { kind: "clickhouse", tls: true },
};

/**
 * Splits a pasted connection URL (`redis://user:pass@host:6379/2`, `rediss://…` = TLS,
 * `postgres://user@host:5432/app?sslmode=require`, `clickhouse://…` or `https://user@host:8443/db`) into form fields; `undefined` when the text is not one.
 */
export function parseConnectionUrl(text: string): ConnectionUrlFields | undefined {
  const trimmedText = text.trim();
  // s3://bucket/folder: the bucket and folder are the connection's "database"
  const s3Path = /^s3:\/\/([^/\s]+)(\/\S*)?$/i.exec(trimmedText);
  if (s3Path) {
    const database = `${s3Path[1]}${(s3Path[2] ?? "").replace(/\/+$/, "")}`;
    return { kind: "s3", host: "", portText: "", user: "", password: "", database, tls: false };
  }
  if (!/^[a-z]+:\/\//i.test(trimmedText)) return undefined;
  let parsedUrl: URL;
  try {
    parsedUrl = new URL(trimmedText);
  } catch {
    return undefined;
  }
  const schemeInfo = KIND_BY_SCHEME[parsedUrl.protocol.toLowerCase()];
  if (!schemeInfo || parsedUrl.hostname === "") return undefined;
  const isHttp = parsedUrl.protocol.startsWith("http");
  // a plain web address is not a ClickHouse server
  if (isHttp && parsedUrl.port === "" && parsedUrl.username === "") return undefined;
  let decoded: { database: string; user: string; password: string };
  try {
    decoded = {
      database: decodeURIComponent(parsedUrl.pathname.replace(/^\//, "")),
      user: decodeURIComponent(parsedUrl.username),
      password: decodeURIComponent(parsedUrl.password),
    };
  } catch {
    return undefined;
  }
  const parameters = parsedUrl.searchParams;
  const environmentText = parameters.get("env")?.toLowerCase();
  const queryDatabase = parsedUrl.searchParams.get("db") ?? "";
  const sslMode = parsedUrl.searchParams.get("sslmode") ?? "";
  return {
    kind: schemeInfo.kind,
    host: parsedUrl.hostname.replace(/^\[|\]$/g, ""),
    portText: parsedUrl.port,
    user: decoded.user,
    password: decoded.password,
    database: decoded.database || queryDatabase,
    tls: schemeInfo.tls || ["require", "verify-ca", "verify-full"].includes(sslMode) || parameters.get("secure") === "true"
      || Number(parameters.get("tLSMode")) >= TABLEPLUS_REQUIRE_TLS || (schemeInfo.kind === "clickhouse" && ["8443", "9440"].includes(parsedUrl.port)),
    ...(schemeInfo.kind === "clickhouse" ? { protocol: isHttp || HTTP_PORTS.includes(parsedUrl.port) ? "http" as const : "native" as const } : {}),
    ...(parameters.get("name") ? { name: parameters.get("name") ?? "" } : {}),
    ...(environmentText ? { environment: environmentText.startsWith("prod") ? "prod" as const : environmentText === "local" ? "local" as const : "dev" as const } : {}),
  };
}

/** The connection as a URL other tools accept; the reverse of `parseConnectionUrl`. */
export function buildConnectionUrl(
  connection: Pick<ProfileInput, "kind" | "host" | "port" | "database" | "user" | "tls" | "protocol">, password = "",
): string {
  const { kind, port, tls } = connection;
  if (kind === "s3") return `s3://${connection.database}`;
  const isNative = connection.protocol === "native";
  const scheme = kind === "postgres" ? "postgres" : kind === "redis" ? (tls ? "rediss" : "redis")
    : isNative ? "clickhouse" : tls ? "https" : "http";
  const encode = (text: string) => encodeURIComponent(text).replace(/[!'()*]/g, (character) => `%${character.charCodeAt(0).toString(16).toUpperCase()}`);
  const login = connection.user || password ? `${encode(connection.user)}${password ? `:${encode(password)}` : ""}@` : "";
  const host = connection.host.includes(":") ? `[${connection.host}]` : connection.host;
  const query = !tls ? "" : kind === "postgres" ? "?sslmode=require" : scheme === "clickhouse" ? "?secure=true" : "";
  return `${scheme}://${login}${host}${port ? `:${port}` : ""}${connection.database ? `/${encode(connection.database)}` : ""}${query}`;
}
