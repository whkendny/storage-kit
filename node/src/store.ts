/** Core Store implementation: validation, gating, retry, telemetry. */
import { Readable } from "node:stream";
import { type Backend, type Observer, type OpenOptions, type Store, keyHash, NoopObserver } from "./api";
import type { Capabilities } from "./capabilities";
import { validateConfig, type StoreConfig } from "./config";
import { codeOf, newError, normalize } from "./errors";
import { normalizeRoot, userKey, validateKey } from "./keys";
import {
  type CopyOptions, type GetOptions, type ListOptions, type PutOptions,
  resolveGetOptions, resolveListOptions, resolvePutOptions, validatePresignTtl,
} from "./options";
import { doRetry } from "./retry";

export class CoreStore implements Store {
  readonly cfg: StoreConfig;
  readonly backend: Backend;
  private readonly caps: Capabilities;
  private readonly root: string;
  private readonly observer: Observer;
  private readonly maxAttempts: number;
  private readonly baseDelayMs: number;
  private readonly maxDelayMs: number;
  private readonly now: () => Date;
  private closed = false;

  constructor(cfg: StoreConfig, backend: Backend, opts: OpenOptions = {}) {
    validateConfig(cfg);
    this.cfg = cfg;
    this.backend = backend;
    this.root = normalizeRoot(cfg.root);
    this.observer = opts.observer ?? new NoopObserver();
    this.maxAttempts = Math.min(5, Math.max(1, opts.maxAttempts ?? cfg.options?.max_attempts ?? 3));
    this.baseDelayMs = opts.baseDelayMs ?? 200;
    this.maxDelayMs = opts.maxDelayMs ?? 2000;
    this.now = opts.now ?? (() => new Date());
    this.caps = backend.capabilities();
    this.caps.provider = cfg.provider;
  }

  capabilities(): Capabilities { return this.caps; }
  raw(): unknown { return this.backend.raw(); }

  private checkOpen(op: string): void {
    if (this.closed) throw newError("Closed", this.cfg.provider, op, "");
  }

  private require(cap: Parameters<Capabilities["supports"]>[0], op: string, key: string): void {
    if (!this.caps.supports(cap)) {
      throw newError("Unsupported", this.cfg.provider, op, key, `capability ${cap} not supported`);
    }
  }

  private observe(op: string, key: string, start: number, bytes: number, attempt: number, err: unknown): void {
    this.observer.onOperation({
      provider: this.cfg.provider,
      op,
      duration_seconds: (performance.now() - start) / 1000,
      bytes,
      attempt,
      code: codeOf(err),
      request_id: err instanceof Error && "requestId" in err ? String((err as { requestId: string }).requestId) : "",
      key_hash: this.cfg.options?.log_key ? key : keyHash(key),
    });
  }

  private async run<T>(
    op: string,
    key: string,
    bytes: number | ((v: T) => number),
    fn: (attempt: number) => Promise<T>,
    swallow?: (err: unknown) => boolean,
  ): Promise<T | undefined> {
    const start = performance.now();
    let attempt = 0;
    try {
      const out = await doRetry(op, this.cfg.provider, key, this.maxAttempts,
        this.baseDelayMs, this.maxDelayMs, true, async (a) => {
          attempt = a;
          return fn(a);
        });
      const size = typeof bytes === "function" ? bytes(out.result as T) : bytes;
      this.observe(op, key, start, size, out.attempt, undefined);
      return out.result as T;
    } catch (err) {
      if (swallow?.(err)) {
        this.observe(op, key, start, 0, attempt, undefined);
        return undefined;
      }
      this.observe(op, key, start, 0, attempt, err);
      throw err;
    }
  }

  private relPrefix(prefix: string, op: string): string {
    for (const seg of prefix.replace(/^\/+/, "").split("/")) {
      if (seg === "..") throw newError("InvalidArgument", this.cfg.provider, op, prefix, "prefix contains .. segment");
    }
    let rel = prefix.replace(/^\/+/, "");
    const rootClean = this.root.replace(/\/+$/, "");
    if (rootClean && rel) {
      if (rel !== rootClean && !rel.startsWith(rootClean + "/")) {
        throw newError("InvalidArgument", this.cfg.provider, op, prefix, "prefix escapes root");
      }
      rel = rel === rootClean ? "" : rel.slice(rootClean.length + 1);
    }
    return rel;
  }

  private localPagination(): boolean {
    return this.cfg.provider === "fs" || this.cfg.provider === "memory";
  }

  async put(key: string, body: Uint8Array | Readable, opts?: PutOptions): Promise<import("./api").ObjectInfo> {
    const op = "Put";
    this.checkOpen(op);
    const rel = validateKey(key, this.root);
    const p = resolvePutOptions(this.cfg, opts);
    if (p.ifNotExists) this.require("write_if_not_exists", op, key);
    if (Object.keys(p.metadata).length > 0) this.require("user_metadata", op, key);
    if (body instanceof Uint8Array && body.byteLength === 0) this.require("write_empty", op, key);
    p.partSize = this.caps.clampPartSize(p.partSize);
    const info = await this.run(op, key, (v) => v.size, () => this.backend.put(rel, body, p));
    info!.key = userKey(rel, this.root);
    return info!;
  }

  async get(key: string, opts?: GetOptions): Promise<Readable> {
    const op = "Get";
    this.checkOpen(op);
    const rel = validateKey(key, this.root);
    const p = resolveGetOptions(opts);
    if (p.offset > 0 || p.size > 0) this.require("read_range", op, key);
    return (await this.run(op, key, 0, () => this.backend.get(rel, p)))!;
  }

  async stat(key: string): Promise<import("./api").ObjectInfo> {
    const op = "Stat";
    this.checkOpen(op);
    const rel = validateKey(key, this.root);
    this.require("stat", op, key);
    const info = await this.run(op, key, (v) => v.size, () => this.backend.stat(rel));
    info!.key = userKey(rel, this.root);
    return info!;
  }

  async list(prefix = "", opts?: ListOptions): Promise<import("./api").ListPage> {
    const op = "List";
    this.checkOpen(op);
    this.require("list", op, prefix);
    const p = resolveListOptions(this.caps, opts);
    if (p.recursive) this.require("list_recursive", op, prefix);
    const relPrefix = this.relPrefix(prefix, op);
    const local = this.localPagination();
    const bp = { recursive: p.recursive, pageSize: local ? (1 << 30) : p.pageSize, token: local ? "" : p.token };
    const page = (await this.run(op, prefix, (v) => v.items.length, () => this.backend.list(relPrefix, bp)))!;
    const items = page.items.filter((it) => !it.key.endsWith("/")).map((it) => ({
      ...it, key: userKey(it.key, this.root),
    }));
    if (local) {
      items.sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
      let offset = 0;
      if (p.token) {
        offset = Number(p.token);
        if (!Number.isInteger(offset) || offset < 0) {
          const invalid = newError("InvalidArgument", this.cfg.provider, op, prefix, "invalid list token");
          this.observe(op, prefix, performance.now(), 0, 1, invalid);
          throw invalid;
        }
      }
      offset = Math.min(offset, items.length);
      const end = Math.min(offset + p.pageSize, items.length);
      return { items: items.slice(offset, end), next_token: end < items.length ? String(end) : "" };
    }
    return { items, next_token: page.next_token };
  }

  async copy(srcKey: string, dstKey: string, opts?: CopyOptions): Promise<void> {
    const op = "Copy";
    this.checkOpen(op);
    const s = validateKey(srcKey, this.root);
    const d = validateKey(dstKey, this.root);
    this.require("copy", op, srcKey);
    await this.run(op, srcKey, 0, () => this.backend.copy(s, d, opts ?? {}));
  }

  async delete(key: string): Promise<void> {
    const op = "Delete";
    this.checkOpen(op);
    const rel = validateKey(key, this.root);
    this.require("delete", op, key);
    // idempotent per RFC §8.1
    await this.run(op, key, 0, () => this.backend.delete(rel), (err) => codeOf(err) === "NotFound");
  }

  async presignGet(key: string, ttlSeconds: number): Promise<import("./api").PresignedRequest> {
    const op = "PresignGet";
    this.checkOpen(op);
    validatePresignTtl(ttlSeconds, this.caps.maxPresignTtlFor());
    const rel = validateKey(key, this.root);
    this.require("presign_get", op, key);
    const req = (await this.run(op, key, 0, () => this.backend.presignGet(rel, ttlSeconds)))!;
    req.method = req.method || "GET";
    req.expires_at = req.expires_at ?? this.now().toISOString();
    return req;
  }

  async presignPut(key: string, ttlSeconds: number, opts?: PutOptions): Promise<import("./api").PresignedRequest> {
    const op = "PresignPut";
    this.checkOpen(op);
    validatePresignTtl(ttlSeconds, this.caps.maxPresignTtlFor());
    const rel = validateKey(key, this.root);
    this.require("presign_put", op, key);
    const p = resolvePutOptions(this.cfg, opts);
    if (p.ifNotExists) this.require("write_if_not_exists", op, key);
    if (Object.keys(p.metadata).length > 0) this.require("user_metadata", op, key);
    const req = (await this.run(op, key, 0, () => this.backend.presignPut(rel, ttlSeconds, p)))!;
    req.method = req.method || "PUT";
    req.expires_at = req.expires_at ?? this.now().toISOString();
    return req;
  }

  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    try {
      await this.backend.close();
    } catch (err) {
      throw normalize(err, this.cfg.provider, "Close", "");
    }
  }
}
