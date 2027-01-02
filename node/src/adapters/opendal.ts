/** Apache OpenDAL data-plane driver for storage-kit (Node.js). */
import * as os from "node:os";
import * as net from "node:net";
import { Readable } from "node:stream";
import { Operator } from "opendal";
import type { Capability as ODCapability, Metadata as ODMetadata, WriteOptions as ODWriteOptions } from "opendal";
import { CoreStore } from "../store";
import { registerDriver, type Backend, type OpenOptions, type Store, type ObjectInfo, type ListPage, type PresignedRequest } from "../api";
import { Capabilities, declaredCapabilities } from "../capabilities";
import { type StoreConfig, validateConfig } from "../config";
import { BackendCodeError, newError, normalize } from "../errors";
import type { GetParams, ListParams, PutParams } from "../options";

export const PROVIDER_SCHEMES: Record<string, string> = {
  cos: "cos", csp: "cos", obs: "obs", oss: "oss",
  tos: "s3", s3: "s3", minio: "s3", "ceph-rgw": "s3",
  fs: "fs", memory: "memory",
};

const CREDENTIAL_KEYS: Record<string, [string, string, string]> = {
  cos: ["secret_id", "secret_key", "security_token"],
  csp: ["secret_id", "secret_key", "security_token"],
  obs: ["access_key_id", "secret_access_key", "security_token"],
  oss: ["access_key_id", "access_key_secret", "security_token"],
  tos: ["access_key_id", "secret_access_key", "session_token"],
  s3: ["access_key_id", "secret_access_key", "session_token"],
  minio: ["access_key_id", "secret_access_key", "session_token"],
  "ceph-rgw": ["access_key_id", "secret_access_key", "session_token"],
};

const EXC_CODE: Record<string, string> = {
  NotFound: "NotFound", PermissionDenied: "PermissionDenied", ConfigInvalid: "ConfigInvalid",
  AlreadyExists: "AlreadyExists", RateLimited: "RateLimited", ConditionNotMatch: "ConditionNotMatch",
  Unsupported: "Unsupported", IsADirectory: "IsADirectory", NotADirectory: "NotADirectory",
  IsSameFile: "IsSameFile", RangeNotSatisfied: "RangeNotSatisfied", ChecksumMismatch: "ChecksumMismatch",
  Conflict: "Conflict", Unexpected: "Unexpected",
};

export function buildOperatorOptions(cfg: StoreConfig): Record<string, string> {
  validateConfig(cfg);
  const opts: Record<string, string> = {};
  if (cfg.root) opts.root = cfg.root;
  else if (cfg.provider === "fs") opts.root = process.cwd();
  if (cfg.provider !== "fs" && cfg.provider !== "memory") {
    const [ak, sk, tk] = CREDENTIAL_KEYS[cfg.provider];
    opts[ak] = cfg.credentials.access_key_id;
    opts[sk] = cfg.credentials.secret_access_key;
    if (cfg.credentials.session_token) opts[tk] = cfg.credentials.session_token;
  }
  opts.disable_config_load = cfg.options?.allow_ambient_credentials ? "false" : "true";

  let endpoint = cfg.endpoint ?? "";
  if (!endpoint) {
    if (cfg.provider === "cos") endpoint = `https://cos.${cfg.region}.myqcloud.com`;
    else if (cfg.provider === "obs") endpoint = `https://obs.${cfg.region}.myhuaweicloud.com`;
    else if (cfg.provider === "oss") endpoint = `https://oss-${cfg.region}.aliyuncs.com`;
    else if (cfg.provider === "tos") endpoint = `https://tos-${cfg.region}.volces.com`;
  }
  if (endpoint) opts.endpoint = endpoint.replace(/\/+$/, "");
  if (cfg.bucket) opts.bucket = cfg.bucket;
  if (cfg.region && cfg.provider !== "cos") opts.region = cfg.region;
  if (cfg.provider === "minio" || cfg.provider === "ceph-rgw") opts.provider = cfg.provider;
  if (cfg.options?.disable_list_objects_v2) opts.disable_list_objects_v2 = "true";
  if (cfg.options?.ca_file) opts.ca_file = cfg.options.ca_file;

  const addr = cfg.addressing ?? "auto";
  if (["obs", "s3", "tos", "minio", "ceph-rgw"].includes(cfg.provider)) {
    const virtual = addr === "virtual" || (addr === "auto" && (
      cfg.provider === "tos" || // TOS 强制 virtual-hosted style（与 Go 对齐）
      (cfg.provider === "s3" && !cfg.endpoint) ||
      (cfg.provider === "obs" && endpoint.includes(".myhuaweicloud.com"))
    ));
    if (virtual && isLiteralIp(opts.endpoint ?? "")) {
      throw newError("InvalidArgument", cfg.provider, "Open", "", "literal IP endpoint requires addressing: path");
    }
    opts.enable_virtual_host_style = virtual ? "true" : "false";
  } else if (cfg.provider === "oss" && (addr === "path" || addr === "virtual")) {
    opts.addressing_style = addr;
  }
  return opts;
}

function isLiteralIp(endpoint: string): boolean {
  // 与 Go (net.ParseIP) / Python (ipaddress.ip_address) 对齐：只判定字面 IP，
  // 不能用 host.includes(":") 把 example.com:8080 这类带端口的域名误判为 IP。
  // net.isIP 同时识别 IPv4 和 IPv6（含 [::1] 字面量）。
  const host = endpoint.split("://").pop()?.split("/")[0] ?? "";
  if (net.isIP(host) !== 0) return true;
  // 去掉 :port（IPv6 字面量通常带方括号，已在上面被 net.isIP 直接识别）。
  const colon = host.lastIndexOf(":");
  if (colon > 0 && !host.startsWith("[")) {
    return net.isIP(host.slice(0, colon)) !== 0;
  }
  return false;
}

export function probeCapabilities(provider: string, scheme: string, cap: ODCapability): Capabilities {
  const probed = new Capabilities({
    provider, scheme, source: "probed",
    caps: {
      stat: cap.stat, read: cap.read, read_range: cap.read,
      write: cap.write, write_empty: cap.writeCanEmpty, write_stream: cap.write,
      write_multipart: cap.writeCanMulti, list: cap.list, list_recursive: cap.listWithRecursive,
      copy: cap.copy, delete: cap.delete, presign_get: cap.presignRead, presign_put: cap.presignWrite,
      write_if_not_exists: cap.writeWithIfNotExists, user_metadata: cap.writeWithUserMetadata,
      checksum: cap.writeWithChecksum,
    },
    minPart: cap.writeMultiMinSize != null ? Number(cap.writeMultiMinSize) : 0,
    maxPart: cap.writeMultiMaxSize != null ? Number(cap.writeMultiMaxSize) : 0,
    deleteMaxSize: cap.deleteMaxSize != null ? Number(cap.deleteMaxSize) : 0,
  });
  return declaredCapabilities(provider, scheme).intersect(probed);
}

export function mapError(err: unknown, provider: string, op: string, key: string) {
  const msg = err instanceof Error ? err.message : String(err);
  const name = err instanceof Error ? err.name : "";
  let codeName = EXC_CODE[name] ?? "";
  if (!codeName) {
    const match = msg.match(/^([A-Za-z]+)\b/);
    if (match) codeName = EXC_CODE[match[1]] ?? "";
  }
  const retryAfter = err instanceof Error && "retryAfter" in err ? String((err as { retryAfter: string }).retryAfter) : "";
  return normalize(new BackendCodeError(codeName || "Unexpected", msg, retryAfter), provider, op, key);
}

function objectInfo(key: string, meta: ODMetadata | null): ObjectInfo {
  const lastMod = meta?.lastModified;
  return {
    key,
    size: meta?.contentLength != null ? Number(meta.contentLength) : 0,
    etag: meta?.etag || "opendal",
    last_modified: lastMod ? new Date(lastMod).toISOString() : new Date(0).toISOString(),
    content_type: meta?.contentType ?? "",
    metadata: meta?.userMetadata ?? {},
  };
}

function writeOptions(p: PutParams, bodySize?: number): ODWriteOptions {
  const opts: ODWriteOptions = {};
  if (p.contentType) opts.contentType = p.contentType;
  if (p.ifNotExists) opts.ifNotExists = true;
  if (Object.keys(p.metadata).length > 0) opts.userMetadata = p.metadata;
  if (bodySize !== undefined && bodySize >= 16 * 1024 * 1024 && p.partSize > 0) {
    opts.chunk = BigInt(p.partSize);
    opts.concurrent = Math.max(1, p.concurrency);
  }
  return opts;
}

async function toBuffer(body: Uint8Array | Readable): Promise<Buffer> {
  if (body instanceof Uint8Array) return Buffer.from(body);
  const chunks: Buffer[] = [];
  for await (const chunk of body) chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk));
  return Buffer.concat(chunks);
}

export class OpenDALBackend implements Backend {
  readonly cfg: StoreConfig;
  readonly provider: string;
  readonly scheme: string;
  readonly op: Operator;
  readonly caps: Capabilities;
  private closed = false;

  constructor(cfg: StoreConfig) {
    this.cfg = cfg;
    this.provider = cfg.provider;
    this.scheme = PROVIDER_SCHEMES[cfg.provider];
    this.op = new Operator(this.scheme, buildOperatorOptions(cfg));
    this.caps = probeCapabilities(cfg.provider, this.scheme, this.op.capability());
  }

  capabilities(): Capabilities { return this.caps; }
  raw(): unknown { return this.op; }
  async close(): Promise<void> {
    this.closed = true;
    // OpenDAL Node 绑定不提供 operator.Close()，Rust operator 由 JS GC 释放。
    // 这里只置标志位；CoreStore 在 closed 后拦截所有调用并返回 Closed 错误。
  }

  async put(key: string, body: Uint8Array | Readable, p: PutParams): Promise<ObjectInfo> {
    try {
      const data = await toBuffer(body);
      const opts = writeOptions(p, data.byteLength);
      if (this.caps.supports("write_multipart") && p.partSize > 0 && data.byteLength >= 16 * 1024 * 1024) {
        const writer = await this.op.writer(key, opts);
        try {
          const CHUNK = 256 * 1024;
          for (let off = 0; off < data.byteLength; off += CHUNK) {
            await writer.write(data.subarray(off, off + CHUNK));
          }
          await writer.close();
        } catch (err) {
          await writer.abort().catch(() => undefined);
          throw err;
        }
        return objectInfo(key, await this.op.stat(key));
      }
      const meta = await this.op.write(key, data, opts);
      return objectInfo(key, meta);
    } catch (err) {
      throw mapError(err, this.provider, "Put", key);
    }
  }

  async get(key: string, p: GetParams): Promise<Readable> {
    try {
      const opts: { offset?: bigint; size?: bigint } = {};
      if (p.offset > 0) opts.offset = BigInt(p.offset);
      if (p.size > 0) opts.size = BigInt(p.size);
      const buf = await this.op.read(key, opts);
      return Readable.from([buf]);
    } catch (err) {
      throw mapError(err, this.provider, "Get", key);
    }
  }

  async stat(key: string): Promise<ObjectInfo> {
    try {
      return objectInfo(key, await this.op.stat(key));
    } catch (err) {
      throw mapError(err, this.provider, "Stat", key);
    }
  }

  async list(prefix: string, p: ListParams): Promise<ListPage> {
    try {
      const opts: { recursive?: boolean; limit?: number; startAfter?: string } = { recursive: p.recursive };
      if (p.token) opts.startAfter = p.token;
      if (p.pageSize < (1 << 30)) opts.limit = p.pageSize + 1;
      const entries = await this.op.list(prefix, opts);
      const items: ObjectInfo[] = [];
      let next = "";
      for (const entry of entries) {
        const path = entry.path();
        const meta = entry.metadata();
        if (path.endsWith("/") || meta?.isDirectory()) continue;
        if (items.length >= p.pageSize) {
          next = items[items.length - 1].key; // resume from last returned key (startAfter is exclusive)
          break;
        }
        items.push(objectInfo(path, meta));
      }
      return { items, next_token: next };
    } catch (err) {
      throw mapError(err, this.provider, "List", prefix);
    }
  }

  async copy(src: string, dst: string): Promise<void> {
    try {
      await this.op.copy(src, dst);
    } catch (err) {
      throw mapError(err, this.provider, "Copy", src);
    }
  }

  async delete(key: string): Promise<void> {
    try {
      await this.op.delete(key);
    } catch (err) {
      throw mapError(err, this.provider, "Delete", key);
    }
  }

  async presignGet(key: string, ttl: number): Promise<PresignedRequest> {
    try {
      const req = await this.op.presignRead(key, Math.floor(ttl));
      return { method: req.method || "GET", url: req.url, headers: { ...(req.headers ?? {}) }, expires_at: new Date(Date.now() + ttl * 1000).toISOString() };
    } catch (err) {
      throw mapError(err, this.provider, "PresignGet", key);
    }
  }

  async presignPut(key: string, ttl: number, p: PutParams): Promise<PresignedRequest> {
    // opendal 0.50.0 Node binding does not expose WriteOptions on presignWrite;
    // never drop signed headers silently (RFC P3).
    if (p.contentType || Object.keys(p.metadata).length > 0) {
      throw newError("Unsupported", this.provider, "PresignPut", key,
        "opendal 0.50.0 presignWrite does not support signing content_type or user_metadata");
    }
    try {
      const req = await this.op.presignWrite(key, Math.floor(ttl));
      return { method: req.method || "PUT", url: req.url, headers: { ...(req.headers ?? {}) }, expires_at: new Date(Date.now() + ttl * 1000).toISOString() };
    } catch (err) {
      throw mapError(err, this.provider, "PresignPut", key);
    }
  }
}

export class OpenDALDriver {
  async open(cfg: StoreConfig, opts?: OpenOptions): Promise<Store> {
    return new CoreStore(cfg, new OpenDALBackend(cfg), opts);
  }
}

export function register(): void {
  const driver = new OpenDALDriver();
  for (const provider of Object.keys(PROVIDER_SCHEMES)) registerDriver(provider, driver);
}

register();
