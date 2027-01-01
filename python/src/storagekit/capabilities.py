"""Capability model mirroring spec/capabilities.yaml."""
from __future__ import annotations

from dataclasses import dataclass, field

STAT = "stat"
READ = "read"
READ_RANGE = "read_range"
WRITE = "write"
WRITE_EMPTY = "write_empty"
WRITE_STREAM = "write_stream"
WRITE_MULTIPART = "write_multipart"
LIST = "list"
LIST_RECURSIVE = "list_recursive"
COPY = "copy"
DELETE = "delete"
PRESIGN_GET = "presign_get"
PRESIGN_PUT = "presign_put"
WRITE_IF_NOT_EXISTS = "write_if_not_exists"
USER_METADATA = "user_metadata"
CHECKSUM = "checksum"
ADMIN_LIFECYCLE = "admin_lifecycle"
ADMIN_CORS = "admin_cors"

ALL_CAPABILITIES = (
    STAT, READ, READ_RANGE, WRITE, WRITE_EMPTY, WRITE_STREAM, WRITE_MULTIPART,
    LIST, LIST_RECURSIVE, COPY, DELETE, PRESIGN_GET, PRESIGN_PUT,
    WRITE_IF_NOT_EXISTS, USER_METADATA, CHECKSUM, ADMIN_LIFECYCLE, ADMIN_CORS,
)

DEFAULT_PART_SIZE = 8 * 1024 * 1024
DEFAULT_CONCURRENCY = 4
DEFAULT_LIST_PAGE_MAX = 1000
MAX_PRESIGN_TTL_SECONDS = 7 * 24 * 3600
MIN_PRESIGN_TTL_SECONDS = 1
MULTIPART_THRESHOLD = 16 * 1024 * 1024


@dataclass
class Capabilities:
    provider: str
    scheme: str = ""
    source: str = "declared"
    caps: dict[str, bool] = field(default_factory=dict)
    min_part: int = 0
    max_part: int = 5 * 1024 * 1024 * 1024
    list_page_max: int = DEFAULT_LIST_PAGE_MAX
    delete_max_size: int = 0
    presign_max_ttl: int = MAX_PRESIGN_TTL_SECONDS

    def supports(self, cap: str) -> bool:
        return bool(self.caps.get(cap, False))

    def list(self) -> list[str]:
        return sorted(c for c in ALL_CAPABILITIES if self.supports(c))

    def intersect(self, other: "Capabilities") -> "Capabilities":
        out = Capabilities(
            provider=self.provider,
            scheme=self.scheme or other.scheme,
            source="probed",
            caps={c: self.supports(c) and other.supports(c) for c in ALL_CAPABILITIES},
            min_part=max(self.min_part, other.min_part),
            max_part=min(self.max_part or 0, other.max_part or 0) or (self.max_part or other.max_part),
            list_page_max=min(x for x in (self.list_page_max, other.list_page_max) if x > 0),
            presign_max_ttl=min(
                x for x in (self.presign_max_ttl, other.presign_max_ttl) if x > 0
            ),
        )
        if other.delete_max_size > 0:
            out.delete_max_size = other.delete_max_size
        elif self.delete_max_size > 0:
            out.delete_max_size = self.delete_max_size
        return out

    def clamp_part_size(self, size: int) -> int:
        if size <= 0:
            return 0
        lo = max(self.min_part, 1)
        hi = self.max_part or (5 * 1024 * 1024 * 1024)
        return min(max(size, lo), hi)

    def max_presign_ttl_for(self) -> int:
        return min(self.presign_max_ttl, MAX_PRESIGN_TTL_SECONDS)


_BASE_CLOUD = {
    STAT: True, READ: True, READ_RANGE: True, WRITE: True, WRITE_EMPTY: True,
    WRITE_STREAM: True, WRITE_MULTIPART: True, LIST: True, LIST_RECURSIVE: True,
    COPY: True, DELETE: True, PRESIGN_GET: True, PRESIGN_PUT: True,
    WRITE_IF_NOT_EXISTS: True, USER_METADATA: True,
}

_PROFILES: dict[str, dict[str, bool]] = {
    "cos": {**_BASE_CLOUD},
    "csp": {},
    "obs": {**_BASE_CLOUD, WRITE_IF_NOT_EXISTS: False},
    "oss": {**_BASE_CLOUD},
    "eos": {**_BASE_CLOUD},
    "s3": {**_BASE_CLOUD},
    "minio": {**_BASE_CLOUD},
    "ceph-rgw": {**_BASE_CLOUD},
    "fs": {
        STAT: True, READ: True, READ_RANGE: True, WRITE: True, WRITE_EMPTY: True,
        WRITE_STREAM: True, WRITE_MULTIPART: True, LIST: True, LIST_RECURSIVE: True,
        COPY: True, DELETE: True, WRITE_IF_NOT_EXISTS: True,
    },
    "memory": {
        STAT: True, READ: True, READ_RANGE: True, WRITE: True, WRITE_EMPTY: True,
        WRITE_STREAM: True, LIST: True, LIST_RECURSIVE: True, DELETE: True,
        WRITE_IF_NOT_EXISTS: True,
    },
}

_MIN_PART = {
    "cos": 1 << 20, "csp": 1 << 20, "obs": 5 << 20, "oss": 100 << 10,
    "eos": 5 << 20, "s3": 5 << 20, "minio": 5 << 20, "ceph-rgw": 5 << 20,
}


def declared_capabilities(provider: str, scheme: str = "") -> Capabilities:
    return Capabilities(
        provider=provider,
        scheme=scheme or provider,
        source="declared",
        caps=dict(_PROFILES.get(provider, {})),
        min_part=_MIN_PART.get(provider, 0),
        delete_max_size=1000 if provider == "oss" else 0,
    )
