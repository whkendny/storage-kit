/** Option types and size parsing. */
import { DEFAULT_CONCURRENCY, DEFAULT_LIST_PAGE_MAX, DEFAULT_PART_SIZE, MIN_PRESIGN_TTL_SECONDS } from "./capabilities";
import { newError } from "./errors";
import type { Capabilities } from "./capabilities";
import type { StoreConfig } from "./config";

export interface PutOptions {
  contentType?: string;
  metadata?: Record<string, string>;
  ifNotExists?: boolean;
  partSize?: number;
  concurrency?: number;
}

export interface GetOptions {
  offset?: number;
  size?: number;
}

export interface ListOptions {
  recursive?: boolean;
  pageSize?: number;
  token?: string;
}

export interface CopyOptions {}

export interface PutParams {
  contentType: string;
  metadata: Record<string, string>;
  ifNotExists: boolean;
  partSize: number;
  concurrency: number;
}

export interface GetParams {
  offset: number;
  size: number;
}

export interface ListParams {
  recursive: boolean;
  pageSize: number;
  token: string;
}

export function parseSize(value: number | string): number {
  if (typeof value === "number") return value;
  const s = value.trim();
  const units: [string, number][] = [
    ["GiB", 1 << 30], ["MiB", 1 << 20], ["KiB", 1 << 10],
    ["G", 1 << 30], ["M", 1 << 20], ["K", 1 << 10],
  ];
  for (const [suffix, mult] of units) {
    if (s.endsWith(suffix)) return Number(s.slice(0, -suffix.length)) * mult;
  }
  return Number(s);
}

export function resolvePutOptions(cfg: StoreConfig, opts?: PutOptions): PutParams {
  const defPart = cfg.options?.part_size !== undefined ? parseSize(cfg.options.part_size) : DEFAULT_PART_SIZE;
  return {
    contentType: opts?.contentType ?? "",
    metadata: opts?.metadata ? { ...opts.metadata } : {},
    ifNotExists: Boolean(opts?.ifNotExists),
    partSize: opts?.partSize ?? defPart,
    concurrency: opts?.concurrency ?? cfg.options?.concurrency ?? DEFAULT_CONCURRENCY,
  };
}

export function resolveGetOptions(opts?: GetOptions): GetParams {
  const offset = opts?.offset ?? 0;
  const size = opts?.size ?? 0;
  if (offset < 0 || size < 0) throw newError("InvalidArgument", "", "Get", "", "negative offset or size");
  return { offset, size };
}

export function resolveListOptions(caps: Capabilities, opts?: ListOptions): ListParams {
  let pageSize = opts?.pageSize ?? DEFAULT_LIST_PAGE_MAX;
  if (pageSize <= 0) throw newError("InvalidArgument", "", "List", "", "page_size must be positive");
  if (caps.listPageMax > 0) pageSize = Math.min(pageSize, caps.listPageMax);
  return {
    recursive: Boolean(opts?.recursive),
    pageSize,
    token: opts?.token ?? "",
  };
}

export function validatePresignTtl(ttl: number, maxTtl: number): void {
  if (!Number.isFinite(ttl) || ttl < MIN_PRESIGN_TTL_SECONDS || ttl > maxTtl) {
    throw newError("InvalidArgument", "", "Presign", "", "ttl out of bounds");
  }
}
