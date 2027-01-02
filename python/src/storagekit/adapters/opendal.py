"""Apache OpenDAL data-plane driver (sync + async) for storage-kit."""
from __future__ import annotations

import io
import os
from datetime import datetime, timedelta
from typing import Any
from urllib.parse import urlparse

try:
    import opendal
    import opendal.exceptions as od_exc
except ImportError as exc:  # pragma: no cover - optional extra
    raise RuntimeError("install storage-kit[opendal] to use the OpenDAL adapter") from exc

from ..api import (
    CORSRule, LifecycleRule, ListPage, ObjectInfo, PresignedRequest,
    register_driver, utcnow,
)
from ..capabilities import Capabilities, declared_capabilities
from ..store import AsyncStoreImpl, StoreImpl
from ..config import StoreConfig
from ..errors import BackendCodeError, INVALID_ARGUMENT, StorageError, normalize
from ..options import GetOptions, ListOptions, PutOptions

PROVIDER_SCHEMES = {
    "cos": "cos", "csp": "cos", "obs": "obs", "oss": "oss",
    "tos": "s3", "s3": "s3", "minio": "s3", "ceph-rgw": "s3",
    "fs": "fs", "memory": "memory",
}

CREDENTIAL_KEYS = {
    "cos": ("secret_id", "secret_key", "security_token"),
    "csp": ("secret_id", "secret_key", "security_token"),
    "obs": ("access_key_id", "secret_access_key", "security_token"),
    "oss": ("access_key_id", "access_key_secret", "security_token"),
    "tos": ("access_key_id", "secret_access_key", "session_token"),
    "s3": ("access_key_id", "secret_access_key", "session_token"),
    "minio": ("access_key_id", "secret_access_key", "session_token"),
    "ceph-rgw": ("access_key_id", "secret_access_key", "session_token"),
}

_EXC_CODE = {
    "NotFound": "NotFound", "PermissionDenied": "PermissionDenied",
    "ConfigInvalid": "ConfigInvalid", "AlreadyExists": "AlreadyExists",
    "RateLimited": "RateLimited", "ConditionNotMatch": "ConditionNotMatch",
    "Unsupported": "Unsupported", "IsADirectory": "IsADirectory",
    "NotADirectory": "NotADirectory", "IsSameFile": "IsSameFile",
    "RangeNotSatisfied": "RangeNotSatisfied", "ChecksumMismatch": "ChecksumMismatch",
    "Conflict": "Conflict", "Unexpected": "Unexpected",
}


def build_operator_config(cfg: StoreConfig) -> dict[str, Any]:
    scheme = PROVIDER_SCHEMES[cfg.provider]
    opts: dict[str, Any] = {}
    if cfg.root:
        opts["root"] = cfg.root
    elif cfg.provider == "fs":
        opts["root"] = os.getcwd()
    if cfg.provider not in ("fs", "memory"):
        ak, sk, tk = CREDENTIAL_KEYS[cfg.provider]
        opts[ak] = cfg.credentials.access_key_id
        opts[sk] = cfg.credentials.secret_access_key
        if cfg.credentials.session_token:
            opts[tk] = cfg.credentials.session_token
    opts["disable_config_load"] = not cfg.options.allow_ambient_credentials

    endpoint = cfg.endpoint
    if not endpoint:
        if cfg.provider == "cos":
            endpoint = f"https://cos.{cfg.region}.myqcloud.com"
        elif cfg.provider == "obs":
            endpoint = f"https://obs.{cfg.region}.myhuaweicloud.com"
        elif cfg.provider == "oss":
            endpoint = f"https://oss-{cfg.region}.aliyuncs.com"
        elif cfg.provider == "tos":
            # 与 Go 对齐：TOS 必须使用 virtual-hosted style，
            # endpoint 模板为 https://tos-{region}.volces.com。
            endpoint = f"https://tos-{cfg.region}.volces.com"
    if endpoint:
        opts["endpoint"] = endpoint.rstrip("/")
    if cfg.bucket:
        opts["bucket"] = cfg.bucket
    if cfg.region and cfg.provider != "cos":
        opts["region"] = cfg.region
    if cfg.provider in ("minio", "ceph-rgw"):
        opts["provider"] = cfg.provider
    if cfg.options.disable_list_objects_v2:
        opts["disable_list_objects_v2"] = "true"
    if cfg.options.ca_file:
        opts["ca_file"] = cfg.options.ca_file

    addr = cfg.addressing or "auto"
    if cfg.provider in ("obs", "s3", "tos", "minio", "ceph-rgw"):
        virtual = addr == "virtual" or (
            addr == "auto" and (
                cfg.provider == "tos"  # 与 Go 对齐：TOS 强制 virtual-hosted style
                or (cfg.provider == "s3" and not cfg.endpoint)
                or (cfg.provider == "obs" and ".myhuaweicloud.com" in endpoint)
            )
        )
        if virtual and _is_literal_ip(opts.get("endpoint", "")):
            raise StorageError(INVALID_ARGUMENT, cfg.provider, "Open", "", "literal IP requires addressing: path")
        opts["enable_virtual_host_style"] = virtual
    elif cfg.provider == "oss" and addr in ("path", "virtual"):
        opts["addressing_style"] = addr
    return {"scheme": scheme, **opts}


def _is_literal_ip(endpoint: str) -> bool:
    host = endpoint.split("://", 1)[-1].split("/", 1)[0]
    host = host.rsplit(":", 1)[0] if ":" in host and not host.startswith("[") else host
    try:
        import ipaddress
        ipaddress.ip_address(host.strip("[]"))
        return True
    except ValueError:
        return False


def probe_capabilities(provider: str, scheme: str, cap: Any) -> Capabilities:
    probed = Capabilities(
        provider=provider, scheme=scheme, source="probed",
        caps={
            "stat": bool(cap.stat), "read": bool(cap.read), "read_range": bool(cap.read),
            "write": bool(cap.write), "write_empty": bool(cap.write_can_empty),
            "write_stream": bool(cap.write), "write_multipart": bool(cap.write_can_multi),
            "list": bool(cap.list), "list_recursive": bool(cap.list_with_recursive),
            "copy": bool(cap.copy), "delete": bool(cap.delete),
            "presign_get": bool(cap.presign_read), "presign_put": bool(cap.presign_write),
            "write_if_not_exists": bool(cap.write_with_if_not_exists),
            "user_metadata": bool(cap.write_with_user_metadata),
            "checksum": bool(cap.write_with_checksum),
        },
    )
    if getattr(cap, "write_multi_min_size", None):
        probed.min_part = int(cap.write_multi_min_size)
    if getattr(cap, "write_multi_max_size", None):
        probed.max_part = int(cap.write_multi_max_size)
    if getattr(cap, "delete_max_size", None):
        probed.delete_max_size = int(cap.delete_max_size)
    return declared_capabilities(provider, scheme).intersect(probed)


def map_error(err: BaseException, provider: str, op: str, key: str) -> StorageError:
    name = type(err).__name__
    be = BackendCodeError(_EXC_CODE.get(name, "Unexpected"), str(err))
    return normalize(be, provider, op, key)


def _object_info(key: str, meta: Any) -> ObjectInfo:
    last_mod = getattr(meta, "last_modified", None)
    if last_mod is not None and not isinstance(last_mod, datetime):
        last_mod = None
    etag = getattr(meta, "etag", None) or "opendal"
    return ObjectInfo(
        key=key,
        size=int(getattr(meta, "content_length", 0) or 0),
        etag=etag,
        last_modified=last_mod,
        content_type=getattr(meta, "content_type", None) or "",
        metadata=dict(getattr(meta, "user_metadata", None) or {}),
    )


def _write_kwargs(p: PutOptions) -> dict[str, Any]:
    kw: dict[str, Any] = {}
    if p.content_type:
        kw["content_type"] = p.content_type
    if p.if_not_exists:
        kw["if_not_exists"] = True
    if p.metadata:
        kw["user_metadata"] = dict(p.metadata)
    return kw


class _OpenDALBackendBase:
    def __init__(self, cfg: StoreConfig):
        self.cfg = cfg
        self.provider = cfg.provider
        self.scheme = PROVIDER_SCHEMES[cfg.provider]
        self.op = opendal.Operator.from_config(build_operator_config(cfg))
        self.caps = probe_capabilities(cfg.provider, self.scheme, self.op.capability())
        self.closed = False

    def capabilities(self) -> Capabilities:
        return self.caps

    def raw(self) -> Any:
        return self.op

    def _read_body(self, body: Any) -> bytes:
        if isinstance(body, (bytes, bytearray)):
            return bytes(body)
        if hasattr(body, "read"):
            return body.read()
        return bytes(body)

    def _write_kwargs_with_chunk(self, p: PutOptions, body: Any) -> dict[str, Any]:
        kw = _write_kwargs(p)
        if self.caps.supports("write_multipart") and p.part_size > 0:
            size = len(body) if isinstance(body, (bytes, bytearray)) else None
            if size is None or size >= 16 * 1024 * 1024:
                kw["chunk"] = int(p.part_size)
                kw["concurrent"] = max(1, int(p.concurrency))
        return kw


class OpenDALBackend(_OpenDALBackendBase):
    def put(self, key: str, body: Any, p: PutOptions) -> ObjectInfo:
        try:
            if isinstance(body, (bytes, bytearray)):
                data = bytes(body)
                meta = self.op.write(key, data, **self._write_kwargs_with_chunk(p, data))
            else:
                kw = _write_kwargs(p)
                if self.caps.supports("write_multipart") and p.part_size > 0:
                    kw["chunk"] = int(p.part_size)
                    kw["concurrent"] = max(1, int(p.concurrency))
                writer = self.op.open(key, "wb", **kw)
                try:
                    while True:
                        chunk = body.read(256 * 1024)
                        if not chunk:
                            break
                        writer.write(chunk)
                    writer.close()
                except Exception:
                    # Do not close(): closing would commit a partial object.
                    del writer
                    raise
                meta = self.op.stat(key)
            return _object_info(key, meta or self.op.stat(key))
        except Exception as exc:
            raise map_error(exc, self.provider, "Put", key) from exc

    def get(self, key: str, p: GetOptions) -> io.BytesIO:
        try:
            kw: dict[str, Any] = {}
            if p.offset > 0:
                kw["offset"] = int(p.offset)
            if p.size > 0:
                kw["size"] = int(p.size)
            return io.BytesIO(self.op.read(key, **kw))
        except Exception as exc:
            raise map_error(exc, self.provider, "Get", key) from exc

    def stat(self, key: str) -> ObjectInfo:
        try:
            return _object_info(key, self.op.stat(key))
        except Exception as exc:
            raise map_error(exc, self.provider, "Stat", key) from exc

    def list(self, prefix: str, p: ListOptions) -> ListPage:
        try:
            kw: dict[str, Any] = {"recursive": p.recursive}
            if p.token:
                kw["start_after"] = p.token
            if p.page_size < (1 << 30):
                kw["limit"] = p.page_size + 1
            entries = self.op.list(prefix, **kw)
            items: list[ObjectInfo] = []
            next_token = ""
            for entry in entries:
                path = entry.path
                if path.endswith("/") or (entry.metadata and entry.metadata.is_dir):
                    continue
                if len(items) >= p.page_size:
                    next_token = items[-1].key  # resume from last returned key (start-after is exclusive)
                    break
                items.append(_object_info(path, entry.metadata))
            return ListPage(items=items, next_token=next_token)
        except Exception as exc:
            raise map_error(exc, self.provider, "List", prefix) from exc

    def copy(self, src: str, dst: str, _p: Any) -> None:
        try:
            self.op.copy(src, dst)
        except Exception as exc:
            raise map_error(exc, self.provider, "Copy", src) from exc

    def delete(self, key: str) -> None:
        try:
            self.op.delete(key)
        except Exception as exc:
            raise map_error(exc, self.provider, "Delete", key) from exc

    def presign_get(self, key: str, ttl: float) -> PresignedRequest:
        try:
            req = self.op.presign_read(key, int(ttl))
            return PresignedRequest(
                method=req.method or "GET", url=req.url,
                headers=dict(req.headers or {}), expires_at=utcnow() + timedelta(seconds=ttl),
            )
        except Exception as exc:
            raise map_error(exc, self.provider, "PresignGet", key) from exc

    def presign_put(self, key: str, ttl: float, p: PutOptions) -> PresignedRequest:
        try:
            kw = {"content_type": p.content_type} if p.content_type else {}
            req = self.op.presign_write(key, int(ttl), **kw)
            return PresignedRequest(
                method=req.method or "PUT", url=req.url,
                headers=dict(req.headers or {}), expires_at=utcnow() + timedelta(seconds=ttl),
            )
        except Exception as exc:
            raise map_error(exc, self.provider, "PresignPut", key) from exc

    def close(self) -> None:
        self.closed = True
        # OpenDAL Python 绑定不提供 operator.close()，Rust operator 由 Python GC 释放。
        # 这里只置标志位；CoreStore 在 closed 后拦截所有调用并返回 Closed 错误。


class AsyncOpenDALBackend(_OpenDALBackendBase):
    def __init__(self, cfg: StoreConfig):
        super().__init__(cfg)
        self.op = opendal.AsyncOperator.from_config(build_operator_config(cfg))
        self.caps = probe_capabilities(cfg.provider, self.scheme, self.op.capability())

    async def put(self, key: str, body: Any, p: PutOptions) -> ObjectInfo:
        try:
            data = self._read_body(body)
            kw = self._write_kwargs_with_chunk(p, data)
            await self.op.write(key, data, **kw)
            return _object_info(key, await self.op.stat(key))
        except Exception as exc:
            raise map_error(exc, self.provider, "Put", key) from exc

    async def get(self, key: str, p: GetOptions) -> io.BytesIO:
        try:
            kw: dict[str, Any] = {}
            if p.offset > 0:
                kw["offset"] = int(p.offset)
            if p.size > 0:
                kw["size"] = int(p.size)
            return io.BytesIO(await self.op.read(key, **kw))
        except Exception as exc:
            raise map_error(exc, self.provider, "Get", key) from exc

    async def stat(self, key: str) -> ObjectInfo:
        try:
            return _object_info(key, await self.op.stat(key))
        except Exception as exc:
            raise map_error(exc, self.provider, "Stat", key) from exc

    async def list(self, prefix: str, p: ListOptions) -> ListPage:
        try:
            kw: dict[str, Any] = {"recursive": p.recursive}
            if p.token:
                kw["start_after"] = p.token
            if p.page_size < (1 << 30):
                kw["limit"] = p.page_size + 1
            lister = await self.op.list(prefix, **kw)
            items: list[ObjectInfo] = []
            next_token = ""
            async for entry in lister:
                path = entry.path
                if path.endswith("/") or (entry.metadata and entry.metadata.is_dir):
                    continue
                if len(items) >= p.page_size:
                    next_token = items[-1].key  # resume from last returned key (start-after is exclusive)
                    break
                items.append(_object_info(path, entry.metadata))
            return ListPage(items=items, next_token=next_token)
        except Exception as exc:
            raise map_error(exc, self.provider, "List", prefix) from exc

    async def copy(self, src: str, dst: str, _p: Any) -> None:
        try:
            await self.op.copy(src, dst)
        except Exception as exc:
            raise map_error(exc, self.provider, "Copy", src) from exc

    async def delete(self, key: str) -> None:
        try:
            await self.op.delete(key)
        except Exception as exc:
            raise map_error(exc, self.provider, "Delete", key) from exc

    async def presign_get(self, key: str, ttl: float) -> PresignedRequest:
        try:
            req = await self.op.presign_read(key, int(ttl))
            return PresignedRequest(method=req.method or "GET", url=req.url,
                                    headers=dict(req.headers or {}), expires_at=utcnow() + timedelta(seconds=ttl))
        except Exception as exc:
            raise map_error(exc, self.provider, "PresignGet", key) from exc

    async def presign_put(self, key: str, ttl: float, p: PutOptions) -> PresignedRequest:
        try:
            kw = {"content_type": p.content_type} if p.content_type else {}
            req = await self.op.presign_write(key, int(ttl), **kw)
            return PresignedRequest(method=req.method or "PUT", url=req.url,
                                    headers=dict(req.headers or {}), expires_at=utcnow() + timedelta(seconds=ttl))
        except Exception as exc:
            raise map_error(exc, self.provider, "PresignPut", key) from exc

    async def close(self) -> None:
        self.closed = True
        # 同 OpenDALBackend.close：Rust operator 由 Python GC 释放，CoreStore 拦截后续调用。


class OpenDALDriver:
    def open(self, cfg: StoreConfig, **kwargs: Any) -> StoreImpl:
        backend = OpenDALBackend(cfg)
        return StoreImpl(cfg, backend, **kwargs)

    def open_async(self, cfg: StoreConfig, **kwargs: Any) -> AsyncStoreImpl:
        backend = AsyncOpenDALBackend(cfg)
        return AsyncStoreImpl(cfg, backend, **kwargs)


def register() -> None:
    drv = OpenDALDriver()
    for provider in PROVIDER_SCHEMES:
        register_driver(provider, drv)


register()
