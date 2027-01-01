/** Normalized cross-language error taxonomy (spec/errors.yaml). */
export type Code =
  | "NotFound" | "AccessDenied" | "AlreadyExists" | "PreconditionFailed"
  | "InvalidArgument" | "Unsupported" | "Throttled" | "Timeout"
  | "Internal" | "Cancelled" | "Closed";

export const TEMPORARY_CODES = new Set<Code>(["Throttled", "Timeout", "Internal"]);

export interface ErrorFields {
  code: Code;
  provider?: string;
  op?: string;
  key?: string;
  requestId?: string;
  temporary?: boolean;
  cause?: unknown;
  retryAfter?: string;
}

export class StorageError extends Error {
  readonly code: Code;
  provider: string;
  op: string;
  key: string;
  requestId: string;
  temporary: boolean;
  readonly cause?: unknown;
  readonly retryAfter?: string;

  constructor(fields: ErrorFields) {
    super("");
    delete (this as { message?: string }).message;
    this.name = "StorageError";
    this.code = fields.code;
    this.provider = fields.provider ?? "";
    this.op = fields.op ?? "";
    this.key = fields.key ?? "";
    this.requestId = fields.requestId ?? "";
    this.temporary = fields.temporary ?? TEMPORARY_CODES.has(fields.code);
    this.cause = fields.cause;
    this.retryAfter = fields.retryAfter;
  }

  get message(): string {
    const parts = [
      "storagekit:",
      `provider=${this.provider || "-"}`,
      `op=${this.op || "-"}`,
      `code=${this.code || "Internal"}`,
    ];
    if (this.temporary) parts.push("temporary=true");
    if (this.requestId) parts.push(`request_id=${this.requestId}`);
    if (this.key) parts.push(`key=${this.key}`);
    if (this.cause !== undefined) {
      const text = redactCause(String(this.cause instanceof Error ? this.cause.message : this.cause));
      if (text) parts.push(`cause=${text}`);
    }
    return parts.join(" ");
  }

  withContext(provider: string, op: string, key: string): StorageError {
    if (!this.provider) this.provider = provider;
    if (!this.op) this.op = op;
    if (!this.key) this.key = key;
    return this;
  }
}

const QUERY_RE = /\?[^\s]*[=&][^\s]*/;
const SECRET_MARKERS = [
  "authorization", "secret_access_key", "secret_key", "session_token",
  "x-amz-signature", "signature=",
];

export function redactCause(msg: string): string {
  let out = QUERY_RE.test(msg) ? msg.replace(QUERY_RE, "?<redacted>") : msg;
  const low = out.toLowerCase();
  if (SECRET_MARKERS.some((m) => low.includes(m))) return "<redacted>";
  return out;
}

export function newError(code: Code, provider = "", op = "", key = "", cause?: unknown): StorageError {
  return new StorageError({ code, provider, op, key, cause });
}

export function codeOf(err: unknown): Code | "" {
  if (err === null || err === undefined) return "";
  if (err instanceof StorageError) return err.code;
  if (err instanceof Error && err.name === "AbortError") return "Cancelled";
  return "Internal";
}

const BACKEND_CODE_MAP: Record<string, Code> = {
  NotFound: "NotFound", PermissionDenied: "AccessDenied", ConfigInvalid: "InvalidArgument",
  AlreadyExists: "AlreadyExists", RateLimited: "Throttled", ConditionNotMatch: "PreconditionFailed",
  Unsupported: "Unsupported", IsADirectory: "InvalidArgument", NotADirectory: "InvalidArgument",
  IsSameFile: "AlreadyExists", RangeNotSatisfied: "InvalidArgument", ChecksumMismatch: "Internal",
  Conflict: "Internal", Cancelled: "Cancelled", Unexpected: "Internal", Timeout: "Timeout",
  Throttled: "Throttled", Internal: "Internal", InvalidArgument: "InvalidArgument",
  AccessDenied: "AccessDenied", PreconditionFailed: "PreconditionFailed", Closed: "Closed",
};

export class BackendCodeError extends Error {
  constructor(public readonly codeName: string, message = "", public readonly retryAfter = "") {
    super(`${codeName} ${message}`);
  }
}

export function classifyBackendError(err: unknown): Code {
  if (err instanceof BackendCodeError) return BACKEND_CODE_MAP[err.codeName] ?? "Internal";
  const msg = String(err instanceof Error ? err.message : err).toLowerCase();
  if (/(notfound|nosuchkey|nosuchbucket|404 )/.test(msg)) return "NotFound";
  if (/(permissiondenied|accessdenied|access denied|signature|403 )/.test(msg)) return "AccessDenied";
  if (/(conditionnotmatch|preconditionfailed|412 )/.test(msg)) return "PreconditionFailed";
  if (/(alreadyexists|409 )/.test(msg)) return "AlreadyExists";
  if (/(unsupported|not supported)/.test(msg)) return "Unsupported";
  if (/(ratelimited|slowdown|throttl|429 |503 )/.test(msg)) return "Throttled";
  if (/(configinvalid|invalidargument|400 )/.test(msg)) return "InvalidArgument";
  if (msg.includes("abort") || msg.includes("cancel")) return "Cancelled";
  if (msg.includes("timeout") || msg.includes("deadline")) return "Timeout";
  return "Internal";
}

export function normalize(err: unknown, provider: string, op: string, key: string): StorageError {
  if (err instanceof StorageError) return err.withContext(provider, op, key);
  const retryAfter = err instanceof BackendCodeError ? err.retryAfter : "";
  return new StorageError({
    code: classifyBackendError(err),
    provider, op, key, cause: err, retryAfter,
  });
}
