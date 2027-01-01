"""Public cross-language Store API (RFC §8)."""
from __future__ import annotations

import hashlib
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any, BinaryIO, Mapping, Protocol, runtime_checkable

from .capabilities import Capabilities, DEFAULT_CONCURRENCY, DEFAULT_PART_SIZE
from .config import StoreConfig
from .errors import UNSUPPORTED, new_error
from .keys import normalize_root
from .options import GetOptions, ListOptions, PutOptions, CopyOptions, validate_presign_ttl


@dataclass
class ObjectInfo:
    key: str
    size: int = 0
    etag: str = ""
    last_modified: datetime | None = None
    content_type: str = ""
    metadata: dict[str, str] = field(default_factory=dict)


@dataclass
class ListPage:
    items: list[ObjectInfo] = field(default_factory=list)
    next_token: str = ""


@dataclass
class PresignedRequest:
    method: str
    url: str
    headers: dict[str, str] = field(default_factory=dict)
    expires_at: datetime | None = None


@dataclass
class OperationEvent:
    provider: str
    op: str
    duration_seconds: float
    bytes: int = 0
    attempt: int = 0
    code: str = ""
    request_id: str = ""
    key_hash: str = ""


class Observer(Protocol):
    def on_operation(self, ev: OperationEvent) -> None: ...


class LifecycleRule:
    def __init__(self, prefix: str, expire_after_days: int, extra: Mapping[str, str] | None = None):
        self.prefix = prefix
        self.expire_after_days = expire_after_days
        self.extra = dict(extra or {})


class CORSRule:
    def __init__(self, allowed_origins: list[str], allowed_methods: list[str],
                 allowed_headers: list[str] | None = None, expose_headers: list[str] | None = None,
                 max_age_seconds: int = 0):
        self.allowed_origins = allowed_origins
        self.allowed_methods = allowed_methods
        self.allowed_headers = allowed_headers or []
        self.expose_headers = expose_headers or []
        self.max_age_seconds = max_age_seconds


@runtime_checkable
class LifecycleAdmin(Protocol):
    def put_lifecycle(self, rule: LifecycleRule) -> None: ...
    def get_lifecycle(self, prefix: str) -> LifecycleRule | None: ...
    def delete_lifecycle(self, prefix: str) -> None: ...


@runtime_checkable
class CORSAdmin(Protocol):
    def put_cors(self, rule: CORSRule) -> None: ...
    def get_cors(self) -> list[CORSRule]: ...
    def delete_cors(self) -> None: ...


@runtime_checkable
class Store(Protocol):
    def put(self, key: str, body: bytes | BinaryIO, *, content_type: str | None = None,
            metadata: Mapping[str, str] | None = None, if_not_exists: bool = False,
            part_size: int | None = None, concurrency: int | None = None) -> ObjectInfo: ...
    def get(self, key: str, *, offset: int = 0, size: int | None = None) -> BinaryIO: ...
    def stat(self, key: str) -> ObjectInfo: ...
    def list(self, prefix: str = "", *, recursive: bool = False,
             page_size: int | None = None, token: str | None = None) -> ListPage: ...
    def copy(self, src: str, dst: str) -> None: ...
    def delete(self, key: str) -> None: ...
    def presign_get(self, key: str, ttl: float) -> PresignedRequest: ...
    def presign_put(self, key: str, ttl: float, *, content_type: str | None = None) -> PresignedRequest: ...
    def capabilities(self) -> Capabilities: ...
    def close(self) -> None: ...
    def __enter__(self) -> "Store": ...
    def __exit__(self, *exc: Any) -> None: ...


@runtime_checkable
class AsyncStore(Protocol):
    async def aput(self, key: str, body: bytes | BinaryIO, *, content_type: str | None = None,
                   metadata: Mapping[str, str] | None = None, if_not_exists: bool = False,
                   part_size: int | None = None, concurrency: int | None = None) -> ObjectInfo: ...
    async def aget(self, key: str, *, offset: int = 0, size: int | None = None) -> BinaryIO: ...
    async def astat(self, key: str) -> ObjectInfo: ...
    async def alist(self, prefix: str = "", *, recursive: bool = False,
                    page_size: int | None = None, token: str | None = None) -> ListPage: ...
    async def acopy(self, src: str, dst: str) -> None: ...
    async def adelete(self, key: str) -> None: ...
    async def apresign_get(self, key: str, ttl: float) -> PresignedRequest: ...
    async def apresign_put(self, key: str, ttl: float, *, content_type: str | None = None) -> PresignedRequest: ...
    def capabilities(self) -> Capabilities: ...
    async def aclose(self) -> None: ...


def key_hash(key: str) -> str:
    return hashlib.sha256(key.encode("utf-8")).hexdigest()[:16]


_DRIVERS: dict[str, Any] = {}


def register_driver(provider: str, driver: Any) -> None:
    _DRIVERS[provider] = driver


def registered_providers() -> list[str]:
    return sorted(_DRIVERS)


def open_store(cfg: StoreConfig, **kwargs: Any) -> Store:
    cfg.validate()
    driver = _DRIVERS.get(cfg.provider)
    if driver is None:
        raise new_error(UNSUPPORTED, cfg.provider, "Open", "", f"no driver registered for provider {cfg.provider}")
    return driver.open(cfg, **kwargs)


def open_async_store(cfg: StoreConfig, **kwargs: Any) -> AsyncStore:
    cfg.validate()
    driver = _DRIVERS.get(cfg.provider)
    if driver is None or not hasattr(driver, "open_async"):
        raise new_error(UNSUPPORTED, cfg.provider, "Open", "", f"no async driver for provider {cfg.provider}")
    return driver.open_async(cfg, **kwargs)


class NoopObserver:
    def on_operation(self, ev: OperationEvent) -> None:
        return None


def utcnow() -> datetime:
    return datetime.now(timezone.utc)
