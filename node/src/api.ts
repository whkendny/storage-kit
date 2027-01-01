/** Public cross-language Store API (RFC §8.4). */
import { createHash } from "node:crypto";
import type { Readable } from "node:stream";
import type { Capabilities } from "./capabilities";
import type { StoreConfig } from "./config";
import { validateConfig } from "./config";
import { newError } from "./errors";
import type { CopyOptions, GetOptions, ListOptions, PutOptions } from "./options";

export interface ObjectInfo {
  key: string;
  size: number;
  etag: string;
  last_modified: string;
  content_type?: string;
  metadata?: Record<string, string>;
}

export interface ListPage {
  items: ObjectInfo[];
  next_token: string;
}

export interface PresignedRequest {
  method: string;
  url: string;
  headers: Record<string, string>;
  expires_at?: string;
}

export interface OperationEvent {
  provider: string;
  op: string;
  duration_seconds: number;
  bytes: number;
  attempt: number;
  code: string;
  request_id: string;
  key_hash: string;
}

export interface Observer {
  onOperation(ev: OperationEvent): void;
}

export interface LifecycleRule {
  prefix: string;
  expireAfterDays: number;
  extra?: Record<string, string>;
}

export interface CORSRule {
  allowedOrigins: string[];
  allowedMethods: string[];
  allowedHeaders?: string[];
  exposeHeaders?: string[];
  maxAgeSeconds?: number;
}

export interface LifecycleAdmin {
  putLifecycle(rule: LifecycleRule): Promise<void>;
  getLifecycle(prefix: string): Promise<LifecycleRule | null>;
  deleteLifecycle(prefix: string): Promise<void>;
}

export interface CORSAdmin {
  putCORS(rule: CORSRule): Promise<void>;
  getCORS(): Promise<CORSRule[]>;
  deleteCORS(): Promise<void>;
}

export interface Store {
  put(key: string, body: Uint8Array | Readable, opts?: PutOptions): Promise<ObjectInfo>;
  get(key: string, opts?: GetOptions): Promise<Readable>;
  stat(key: string): Promise<ObjectInfo>;
  list(prefix?: string, opts?: ListOptions): Promise<ListPage>;
  copy(srcKey: string, dstKey: string, opts?: CopyOptions): Promise<void>;
  delete(key: string): Promise<void>;
  presignGet(key: string, ttlSeconds: number): Promise<PresignedRequest>;
  presignPut(key: string, ttlSeconds: number, opts?: PutOptions): Promise<PresignedRequest>;
  capabilities(): Capabilities;
  close(): Promise<void>;
}

export interface Backend {
  put(key: string, body: Uint8Array | Readable, p: import("./options").PutParams): Promise<ObjectInfo>;
  get(key: string, p: import("./options").GetParams): Promise<Readable>;
  stat(key: string): Promise<ObjectInfo>;
  list(prefix: string, p: import("./options").ListParams): Promise<ListPage>;
  copy(src: string, dst: string, p: import("./options").CopyOptions): Promise<void>;
  delete(key: string): Promise<void>;
  presignGet(key: string, ttl: number): Promise<PresignedRequest>;
  presignPut(key: string, ttl: number, p: import("./options").PutParams): Promise<PresignedRequest>;
  capabilities(): Capabilities;
  close(): Promise<void>;
  raw(): unknown;
}

export type Driver = {
  open(cfg: StoreConfig, opts?: OpenOptions): Promise<Store>;
};

export interface OpenOptions {
  observer?: Observer;
  maxAttempts?: number;
  baseDelayMs?: number;
  maxDelayMs?: number;
  now?: () => Date;
}

const DRIVERS = new Map<string, Driver>();

export function registerDriver(provider: string, driver: Driver): void {
  DRIVERS.set(provider, driver);
}

export function registeredProviders(): string[] {
  return [...DRIVERS.keys()].sort();
}

export async function openStore(cfg: StoreConfig, opts?: OpenOptions): Promise<Store> {
  validateConfig(cfg);
  const driver = DRIVERS.get(cfg.provider);
  if (!driver) throw newError("Unsupported", cfg.provider, "Open", "", `no driver registered for provider ${cfg.provider}`);
  return driver.open(cfg, opts);
}

export function keyHash(key: string): string {
  return createHash("sha256").update(key, "utf8").digest("hex").slice(0, 16);
}

export class NoopObserver implements Observer {
  onOperation(_ev: OperationEvent): void {}
}
