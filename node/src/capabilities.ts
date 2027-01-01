/** Capability model mirroring spec/capabilities.yaml. */
export type Capability =
  | "stat" | "read" | "read_range" | "write" | "write_empty" | "write_stream"
  | "write_multipart" | "list" | "list_recursive" | "copy" | "delete"
  | "presign_get" | "presign_put" | "write_if_not_exists" | "user_metadata"
  | "checksum" | "admin_lifecycle" | "admin_cors";

export const ALL_CAPABILITIES: Capability[] = [
  "stat", "read", "read_range", "write", "write_empty", "write_stream",
  "write_multipart", "list", "list_recursive", "copy", "delete",
  "presign_get", "presign_put", "write_if_not_exists", "user_metadata",
  "checksum", "admin_lifecycle", "admin_cors",
];

export const DEFAULT_PART_SIZE = 8 * 1024 * 1024;
export const DEFAULT_CONCURRENCY = 4;
export const DEFAULT_LIST_PAGE_MAX = 1000;
export const MAX_PRESIGN_TTL_SECONDS = 7 * 24 * 3600;
export const MIN_PRESIGN_TTL_SECONDS = 1;
export const MULTIPART_THRESHOLD = 16 * 1024 * 1024;

export interface CapabilitiesInit {
  provider: string;
  scheme?: string;
  source?: "declared" | "probed";
  caps?: Partial<Record<Capability, boolean>>;
  minPart?: number;
  maxPart?: number;
  listPageMax?: number;
  deleteMaxSize?: number;
  presignMaxTtl?: number;
}

export class Capabilities {
  provider: string;
  readonly scheme: string;
  readonly source: "declared" | "probed";
  readonly caps: Partial<Record<Capability, boolean>>;
  minPart: number;
  maxPart: number;
  listPageMax: number;
  deleteMaxSize: number;
  presignMaxTtl: number;

  constructor(init: CapabilitiesInit) {
    this.provider = init.provider;
    this.scheme = init.scheme ?? init.provider;
    this.source = init.source ?? "declared";
    this.caps = { ...(init.caps ?? {}) };
    this.minPart = init.minPart ?? 0;
    this.maxPart = init.maxPart ?? (5 * 1024 * 1024 * 1024);
    this.listPageMax = init.listPageMax ?? DEFAULT_LIST_PAGE_MAX;
    this.deleteMaxSize = init.deleteMaxSize ?? 0;
    this.presignMaxTtl = init.presignMaxTtl ?? MAX_PRESIGN_TTL_SECONDS;
  }

  supports(cap: Capability): boolean {
    return this.caps[cap] === true;
  }

  list(): Capability[] {
    return ALL_CAPABILITIES.filter((c) => this.supports(c)).sort();
  }

  intersect(other: Capabilities): Capabilities {
    const caps: Partial<Record<Capability, boolean>> = {};
    for (const c of ALL_CAPABILITIES) caps[c] = this.supports(c) && other.supports(c);
    return new Capabilities({
      provider: this.provider,
      scheme: this.scheme || other.scheme,
      source: "probed",
      caps,
      minPart: Math.max(this.minPart, other.minPart),
      maxPart: Math.min(this.maxPart || Infinity, other.maxPart || Infinity),
      listPageMax: Math.min(this.listPageMax || Infinity, other.listPageMax || Infinity),
      deleteMaxSize: other.deleteMaxSize || this.deleteMaxSize,
      presignMaxTtl: Math.min(this.presignMaxTtl || Infinity, other.presignMaxTtl || Infinity),
    });
  }

  clampPartSize(size: number): number {
    if (size <= 0) return 0;
    return Math.min(Math.max(size, Math.max(this.minPart, 1)), this.maxPart || (5 * 1024 * 1024 * 1024));
  }

  maxPresignTtlFor(): number {
    return Math.min(this.presignMaxTtl || MAX_PRESIGN_TTL_SECONDS, MAX_PRESIGN_TTL_SECONDS);
  }
}

const BASE_CLOUD: Partial<Record<Capability, boolean>> = {
  stat: true, read: true, read_range: true, write: true, write_empty: true,
  write_stream: true, write_multipart: true, list: true, list_recursive: true,
  copy: true, delete: true, presign_get: true, presign_put: true,
  write_if_not_exists: true, user_metadata: true,
};

const PROFILES: Record<string, Partial<Record<Capability, boolean>>> = {
  cos: { ...BASE_CLOUD },
  csp: {},
  obs: { ...BASE_CLOUD, write_if_not_exists: false },
  oss: { ...BASE_CLOUD },
  eos: { ...BASE_CLOUD },
  s3: { ...BASE_CLOUD },
  minio: { ...BASE_CLOUD },
  "ceph-rgw": { ...BASE_CLOUD },
  fs: {
    stat: true, read: true, read_range: true, write: true, write_empty: true,
    write_stream: true, write_multipart: true, list: true, list_recursive: true,
    copy: true, delete: true, write_if_not_exists: true,
  },
  memory: {
    stat: true, read: true, read_range: true, write: true, write_empty: true,
    write_stream: true, list: true, list_recursive: true, delete: true,
    write_if_not_exists: true,
  },
};

const MIN_PART: Record<string, number> = {
  cos: 1 << 20, csp: 1 << 20, obs: 5 << 20, oss: 100 << 10,
  eos: 5 << 20, s3: 5 << 20, minio: 5 << 20, "ceph-rgw": 5 << 20,
};

export function declaredCapabilities(provider: string, scheme = provider): Capabilities {
  return new Capabilities({
    provider, scheme, source: "declared",
    caps: PROFILES[provider] ?? {},
    minPart: MIN_PART[provider] ?? 0,
    deleteMaxSize: provider === "oss" ? 1000 : 0,
  });
}
