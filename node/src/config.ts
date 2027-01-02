/** Configuration model, env interpolation and redaction (RFC §7). */
import * as fs from "node:fs";
import YAML from "yaml";
import { newError } from "./errors";
import { parseSize } from "./options";

export const REDACTED = "***";
const ENV_RE = /\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}/g;

export const KNOWN_PROVIDERS = new Set([
  "cos", "csp", "obs", "oss", "tos", "s3", "minio", "ceph-rgw", "fs", "memory",
]);
// tos 已在 adapter 层配置 endpoint 模板（https://tos-{region}.volces.com），
// 与 cos/obs/oss 一样允许只靠 region 自动拼接，不再强制显式 endpoint。
export const ENDPOINT_REQUIRED = new Set(["csp", "minio", "ceph-rgw"]);

export interface Credentials {
  access_key_id: string;
  secret_access_key: string;
  session_token?: string;
}

export interface StoreOptions {
  part_size?: number | string;
  concurrency?: number;
  max_attempts?: number;
  allow_ambient_credentials?: boolean;
  disable_list_objects_v2?: boolean;
  ca_file?: string;
  log_key?: boolean;
  max_presign_ttl_seconds?: number;
}

export interface StoreConfig {
  provider: string;
  bucket?: string;
  region?: string;
  endpoint?: string;
  root?: string;
  addressing?: "auto" | "path" | "virtual" | string;
  credentials: Credentials;
  options?: StoreOptions;
}

export interface ConfigFile {
  version: number;
  default?: string;
  stores: Record<string, StoreConfig>;
}

export function interpolateEnv(s: string, lookup: (name: string) => string | undefined = (n) => process.env[n]): string {
  let firstErr: Error | undefined;
  const out = s.replace(ENV_RE, (match, name: string, def: string | undefined) => {
    const val = lookup(name);
    if (val !== undefined) return val;
    if (match.includes(":-")) return def ?? "";
    if (!firstErr) firstErr = newError("InvalidArgument", "", "Config", "", `environment variable ${name} is not set`);
    return "";
  });
  if (firstErr) throw firstErr;
  return out;
}

export function redactedCredentials(c: Credentials): Credentials {
  return { access_key_id: REDACTED, secret_access_key: REDACTED, session_token: REDACTED };
}

export function redactConfig(cfg: StoreConfig): Record<string, unknown> {
  return {
    provider: cfg.provider,
    bucket: cfg.bucket ?? "",
    region: cfg.region ?? "",
    endpoint: cfg.endpoint ?? "",
    root: cfg.root ?? "",
    addressing: cfg.addressing ?? "auto",
    credentials: redactedCredentials(cfg.credentials),
    options: cfg.options ?? {},
  };
}

export function validateConfig(cfg: StoreConfig): void {
  const fail = (msg: string): never => {
    throw newError("InvalidArgument", cfg.provider, "Config", "", msg);
  };
  if (!KNOWN_PROVIDERS.has(cfg.provider)) fail(`unknown provider ${JSON.stringify(cfg.provider)}`);
  if (cfg.provider !== "fs" && cfg.provider !== "memory" && !cfg.bucket) {
    fail(`bucket is required for provider ${cfg.provider}`);
  }
  if (cfg.addressing && !["auto", "path", "virtual"].includes(cfg.addressing)) {
    fail(`invalid addressing ${cfg.addressing}`);
  }
  if (cfg.endpoint) {
    let u: URL;
    try {
      u = new URL(cfg.endpoint);
    } catch {
      fail("invalid endpoint");
    }
    if (!["http:", "https:"].includes(u!.protocol) || u!.username || u!.password || u!.search || u!.hash || (u!.pathname && u!.pathname !== "/")) {
      fail("endpoint must not contain credentials, bucket path, query or fragment");
    }
  }
  if (ENDPOINT_REQUIRED.has(cfg.provider) && !cfg.endpoint) fail(`endpoint is required for provider ${cfg.provider}`);
  if (cfg.provider === "cos" && !cfg.endpoint && !cfg.region) fail("region or endpoint is required for provider cos");
  if (!cfg.credentials?.access_key_id || !cfg.credentials?.secret_access_key) {
    fail("credentials.access_key_id and credentials.secret_access_key are required");
  }
  if (cfg.credentials.access_key_id.includes("${") || cfg.credentials.secret_access_key.includes("${")) {
    fail("unresolved credential interpolation");
  }
  const maxAttempts = cfg.options?.max_attempts;
  if (maxAttempts !== undefined && (maxAttempts < 1 || maxAttempts > 5)) fail("max_attempts must be 1..5");
  const concurrency = cfg.options?.concurrency;
  if (concurrency !== undefined && (concurrency < 1 || concurrency > 64)) fail("concurrency must be 1..64");
}

export function parseConfig(data: string): ConfigFile {
  let doc: unknown;
  try {
    doc = YAML.parse(data);
  } catch (err) {
    throw newError("InvalidArgument", "", "Config", "", err);
  }
  if (!doc || typeof doc !== "object") throw newError("InvalidArgument", "", "Config", "", "config must be a mapping");
  const obj = doc as Record<string, unknown>;
  if (obj.version !== 1) throw newError("InvalidArgument", "", "Config", "", `unsupported version ${obj.version}`);
  if (!obj.stores || typeof obj.stores !== "object") throw newError("InvalidArgument", "", "Config", "", "stores is required");
  const storesRaw = obj.stores as Record<string, Record<string, unknown>>;
  const stores: Record<string, StoreConfig> = {};
  for (const [name, raw] of Object.entries(storesRaw)) {
    const creds = (raw.credentials ?? {}) as Record<string, unknown>;
    const opts = (raw.options ?? {}) as Record<string, unknown>;
    const cfg: StoreConfig = {
      provider: String(raw.provider ?? ""),
      bucket: raw.bucket ? String(raw.bucket) : undefined,
      region: raw.region ? String(raw.region) : undefined,
      endpoint: raw.endpoint ? String(raw.endpoint) : undefined,
      root: raw.root ? String(raw.root) : undefined,
      addressing: raw.addressing ? String(raw.addressing) : "auto",
      credentials: {
        access_key_id: interpolateEnv(String(creds.access_key_id ?? "")),
        secret_access_key: interpolateEnv(String(creds.secret_access_key ?? "")),
        session_token: creds.session_token ? interpolateEnv(String(creds.session_token)) : undefined,
      },
      options: {
        part_size: opts.part_size !== undefined ? (typeof opts.part_size === "number" ? opts.part_size : String(opts.part_size)) : undefined,
        concurrency: opts.concurrency as number | undefined,
        max_attempts: opts.max_attempts as number | undefined,
        allow_ambient_credentials: Boolean(opts.allow_ambient_credentials),
        disable_list_objects_v2: Boolean(opts.disable_list_objects_v2),
        ca_file: opts.ca_file ? String(opts.ca_file) : undefined,
        log_key: Boolean(opts.log_key),
        max_presign_ttl_seconds: opts.max_presign_ttl_seconds as number | undefined,
      },
    };
    validateConfig(cfg);
    stores[name] = cfg;
  }
  const def = obj.default ? String(obj.default) : undefined;
  if (def && !(def in stores)) throw newError("InvalidArgument", "", "Config", "", `default store ${def} not found`);
  return { version: 1, default: def, stores };
}

export function loadConfigFile(path: string): ConfigFile {
  return parseConfig(fs.readFileSync(path, "utf8"));
}

export function resolvePartSize(cfg: StoreConfig): number {
  return cfg.options?.part_size !== undefined ? parseSize(cfg.options.part_size) : 8 * 1024 * 1024;
}
