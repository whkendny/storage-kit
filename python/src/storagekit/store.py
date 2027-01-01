"""Core Store / AsyncStore implementations: validation, gating, retry, telemetry."""
from __future__ import annotations

import io
import time
from typing import Any, BinaryIO, Mapping, Protocol, runtime_checkable

from .api import (
    CORSRule, LifecycleRule, ListPage, ObjectInfo, OperationEvent, PresignedRequest,
    key_hash, utcnow,
)
from .capabilities import (
    Capabilities, COPY, DELETE, LIST, LIST_RECURSIVE, PRESIGN_GET, PRESIGN_PUT,
    READ, READ_RANGE, STAT, USER_METADATA, WRITE, WRITE_EMPTY, WRITE_IF_NOT_EXISTS,
)
from .config import StoreConfig
from .errors import CLOSED, INVALID_ARGUMENT, NOT_FOUND, UNSUPPORTED, StorageError, code_of, new_error, normalize
from .keys import normalize_root, user_key, validate_key
from .options import CopyOptions, GetOptions, ListOptions, PutOptions, validate_presign_ttl
from .retry import do_retry, do_retry_async


@runtime_checkable
class Backend(Protocol):
    def put(self, key: str, body: Any, params: PutOptions) -> ObjectInfo: ...
    def get(self, key: str, params: GetOptions) -> BinaryIO: ...
    def stat(self, key: str) -> ObjectInfo: ...
    def list(self, prefix: str, params: ListOptions) -> ListPage: ...
    def copy(self, src: str, dst: str, params: CopyOptions) -> None: ...
    def delete(self, key: str) -> None: ...
    def presign_get(self, key: str, ttl: float) -> PresignedRequest: ...
    def presign_put(self, key: str, ttl: float, params: PutOptions) -> PresignedRequest: ...
    def capabilities(self) -> Capabilities: ...
    def close(self) -> None: ...
    def raw(self) -> Any: ...


@runtime_checkable
class AsyncBackend(Protocol):
    async def put(self, key: str, body: Any, params: PutOptions) -> ObjectInfo: ...
    async def get(self, key: str, params: GetOptions) -> BinaryIO: ...
    async def stat(self, key: str) -> ObjectInfo: ...
    async def list(self, prefix: str, params: ListOptions) -> ListPage: ...
    async def copy(self, src: str, dst: str, params: CopyOptions) -> None: ...
    async def delete(self, key: str) -> None: ...
    async def presign_get(self, key: str, ttl: float) -> PresignedRequest: ...
    async def presign_put(self, key: str, ttl: float, params: PutOptions) -> PresignedRequest: ...
    def capabilities(self) -> Capabilities: ...
    async def close(self) -> None: ...
    def raw(self) -> Any: ...


class _CoreMixin:
    def __init__(self, cfg: StoreConfig, backend: Any, *, observer: Any = None,
                 max_attempts: int | None = None, base_delay: float = 0.2,
                 max_delay: float = 2.0, now: Any = utcnow):
        cfg.validate()
        self.cfg = cfg
        self.backend = backend
        self._root = normalize_root(cfg.root)
        self._closed = False
        self._observer = observer
        self._max_attempts = min(max(1, max_attempts or cfg.options.max_attempts or 3), 5)
        self._base_delay = base_delay
        self._max_delay = max_delay
        self._now = now
        self._caps = backend.capabilities()
        self._caps.provider = cfg.provider

    def capabilities(self) -> Capabilities:
        return self._caps

    def raw(self) -> Any:
        return self.backend.raw()

    def _check_open(self, op: str) -> None:
        if self._closed:
            raise new_error(CLOSED, self.cfg.provider, op, "")

    def _require(self, cap: str, op: str, key: str) -> None:
        if not self._caps.supports(cap):
            raise new_error(UNSUPPORTED, self.cfg.provider, op, key, f"capability {cap} not supported")

    def _observe(self, op: str, key: str, start: float, size: int, attempt: int, err: Any) -> None:
        if self._observer is None:
            return
        ev = OperationEvent(
            provider=self.cfg.provider,
            op=op,
            duration_seconds=time.monotonic() - start,
            bytes=size,
            attempt=attempt,
            code=code_of(err),
            key_hash=key if self.cfg.options.log_key else key_hash(key),
        )
        if isinstance(err, StorageError) and err.request_id:
            ev.request_id = err.request_id
        self._observer.on_operation(ev)

    def _rel_prefix(self, prefix: str, op: str) -> str:
        for seg in prefix.lstrip("/").split("/"):
            if seg == "..":
                raise new_error(INVALID_ARGUMENT, self.cfg.provider, op, prefix, "prefix contains .. segment")
        rel = prefix.lstrip("/")
        root_clean = self._root.rstrip("/")
        if root_clean and rel:
            if rel != root_clean and not rel.startswith(root_clean + "/"):
                raise new_error(INVALID_ARGUMENT, self.cfg.provider, op, prefix, "prefix escapes root")
            rel = rel[len(root_clean) + 1:] if rel != root_clean else ""
        return rel

    def _local_pagination(self) -> bool:
        return self.cfg.provider in ("fs", "memory")


class StoreImpl(_CoreMixin):
    """Synchronous Store implementation."""

    def put(self, key: str, body: bytes | BinaryIO, *, content_type: str | None = None,
            metadata: Mapping[str, str] | None = None, if_not_exists: bool = False,
            part_size: int | None = None, concurrency: int | None = None) -> ObjectInfo:
        op = "Put"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            p = PutOptions.from_kwargs(
                self.cfg, content_type=content_type, metadata=metadata,
                if_not_exists=if_not_exists, part_size=part_size, concurrency=concurrency,
            )
            if p.if_not_exists:
                self._require(WRITE_IF_NOT_EXISTS, op, key)
            if p.metadata:
                self._require(USER_METADATA, op, key)
            if body is None or self._is_empty(body):
                self._require(WRITE_EMPTY, op, key)
            p.part_size = self._caps.clamp_part_size(p.part_size)
            attempt, result = do_retry(
                op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                True, self._body_reset(body), lambda _a: self.backend.put(rel, body, p),
            )
            info: ObjectInfo = result
            info.key = user_key(rel, self._root)
            return info
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    @staticmethod
    def _body_reset(body: Any):
        if isinstance(body, (bytes, bytearray)):
            return None
        if hasattr(body, "seekable") and body.seekable():
            return lambda: body.seek(0)
        return lambda: (_ for _ in ()).throw(RuntimeError("body already consumed and not replayable"))

    @staticmethod
    def _is_empty(body: Any) -> bool:
        if body is None:
            return True
        if isinstance(body, (bytes, bytearray)):
            return len(body) == 0
        if hasattr(body, "seekable") and body.seekable():
            pos = body.tell()
            body.seek(0, io.SEEK_END)
            end = body.tell()
            body.seek(pos)
            return end == 0
        return False

    def get(self, key: str, *, offset: int = 0, size: int | None = None) -> BinaryIO:
        op = "Get"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            p = GetOptions.from_kwargs(offset=offset, size=size)
            if p.offset > 0 or p.size > 0:
                self._require(READ_RANGE, op, key)
            attempt, result = do_retry(
                op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                True, None, lambda _a: self.backend.get(rel, p),
            )
            return result
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    def stat(self, key: str) -> ObjectInfo:
        op = "Stat"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            self._require(STAT, op, key)
            attempt, result = do_retry(
                op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                True, None, lambda _a: self.backend.stat(rel),
            )
            info: ObjectInfo = result
            info.key = user_key(rel, self._root)
            return info
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    def list(self, prefix: str = "", *, recursive: bool = False,
             page_size: int | None = None, token: str | None = None) -> ListPage:
        op = "List"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            self._require(LIST, op, prefix)
            p = ListOptions.from_kwargs(self._caps, recursive=recursive, page_size=page_size, token=token)
            if p.recursive:
                self._require(LIST_RECURSIVE, op, prefix)
            rel_prefix = self._rel_prefix(prefix, op)
            bp = ListOptions(recursive=p.recursive, page_size=p.page_size, token=p.token)
            local = self._local_pagination()
            if local:
                bp.page_size = 1 << 30
                bp.token = ""
            attempt, result = do_retry(
                op, self.cfg.provider, prefix, self._max_attempts, self._base_delay, self._max_delay,
                True, None, lambda _a: self.backend.list(rel_prefix, bp),
            )
            page: ListPage = result
            items = [it for it in page.items if not it.key.endswith("/")]
            for it in items:
                it.key = user_key(it.key, self._root)
            if local:
                items.sort(key=lambda it: it.key)
                offset = 0
                if p.token:
                    try:
                        offset = int(p.token)
                    except ValueError as exc:
                        raise new_error(INVALID_ARGUMENT, self.cfg.provider, op, prefix, "invalid list token") from exc
                    if offset < 0:
                        raise new_error(INVALID_ARGUMENT, self.cfg.provider, op, prefix, "invalid list token")
                offset = min(offset, len(items))
                end = min(offset + p.page_size, len(items))
                return ListPage(items=items[offset:end], next_token=str(end) if end < len(items) else "")
            return ListPage(items=items, next_token=page.next_token)
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, prefix, start, 0, attempt, err)

    def copy(self, src: str, dst: str) -> None:
        op = "Copy"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            s, d = validate_key(src, self._root), validate_key(dst, self._root)
            self._require(COPY, op, src)
            attempt, _ = do_retry(
                op, self.cfg.provider, src, self._max_attempts, self._base_delay, self._max_delay,
                True, None, lambda _a: self.backend.copy(s, d, CopyOptions()),
            )
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, src, start, 0, attempt, err)

    def delete(self, key: str) -> None:
        op = "Delete"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            self._require(DELETE, op, key)
            try:
                attempt, _ = do_retry(
                    op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                    True, None, lambda _a: self.backend.delete(rel),
                )
            except StorageError as exc:
                err = exc
                if exc.code == NOT_FOUND:
                    return
                raise
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    def presign_get(self, key: str, ttl: float) -> PresignedRequest:
        op = "PresignGet"
        start = time.monotonic()
        err: Any = None
        try:
            self._check_open(op)
            validate_presign_ttl(ttl, self._caps.max_presign_ttl_for())
            rel = validate_key(key, self._root)
            self._require(PRESIGN_GET, op, key)
            req: PresignedRequest = self.backend.presign_get(rel, ttl)
            req.method = req.method or "GET"
            req.expires_at = req.expires_at or self._now()
            return req
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, 1, err)

    def presign_put(self, key: str, ttl: float, *, content_type: str | None = None) -> PresignedRequest:
        op = "PresignPut"
        start = time.monotonic()
        err: Any = None
        try:
            self._check_open(op)
            validate_presign_ttl(ttl, self._caps.max_presign_ttl_for())
            rel = validate_key(key, self._root)
            self._require(PRESIGN_PUT, op, key)
            p = PutOptions.from_kwargs(self.cfg, content_type=content_type)
            req: PresignedRequest = self.backend.presign_put(rel, ttl, p)
            req.method = req.method or "PUT"
            req.expires_at = req.expires_at or self._now()
            return req
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, 1, err)

    def close(self) -> None:
        if self._closed:
            return
        self._closed = True
        try:
            self.backend.close()
        except Exception as exc:
            raise normalize(exc, self.cfg.provider, "Close", "") from exc

    def __enter__(self) -> "StoreImpl":
        return self

    def __exit__(self, *exc: Any) -> None:
        self.close()


class AsyncStoreImpl(_CoreMixin):
    """Asynchronous Store implementation (RFC §8.3)."""

    async def aput(self, key: str, body: bytes | BinaryIO, *, content_type: str | None = None,
                   metadata: Mapping[str, str] | None = None, if_not_exists: bool = False,
                   part_size: int | None = None, concurrency: int | None = None) -> ObjectInfo:
        op = "Put"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            p = PutOptions.from_kwargs(
                self.cfg, content_type=content_type, metadata=metadata,
                if_not_exists=if_not_exists, part_size=part_size, concurrency=concurrency,
            )
            if p.if_not_exists:
                self._require(WRITE_IF_NOT_EXISTS, op, key)
            if p.metadata:
                self._require(USER_METADATA, op, key)
            if body is None or StoreImpl._is_empty(body):
                self._require(WRITE_EMPTY, op, key)
            p.part_size = self._caps.clamp_part_size(p.part_size)
            attempt, result = await do_retry_async(
                op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                True, lambda _a: self.backend.put(rel, body, p),
            )
            info: ObjectInfo = result
            info.key = user_key(rel, self._root)
            return info
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    async def aget(self, key: str, *, offset: int = 0, size: int | None = None) -> BinaryIO:
        op = "Get"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            p = GetOptions.from_kwargs(offset=offset, size=size)
            if p.offset > 0 or p.size > 0:
                self._require(READ_RANGE, op, key)
            attempt, result = await do_retry_async(
                op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                True, lambda _a: self.backend.get(rel, p),
            )
            return result
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    async def astat(self, key: str) -> ObjectInfo:
        op = "Stat"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            self._require(STAT, op, key)
            attempt, result = await do_retry_async(
                op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                True, lambda _a: self.backend.stat(rel),
            )
            info: ObjectInfo = result
            info.key = user_key(rel, self._root)
            return info
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    async def alist(self, prefix: str = "", *, recursive: bool = False,
                    page_size: int | None = None, token: str | None = None) -> ListPage:
        op = "List"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            self._require(LIST, op, prefix)
            p = ListOptions.from_kwargs(self._caps, recursive=recursive, page_size=page_size, token=token)
            if p.recursive:
                self._require(LIST_RECURSIVE, op, prefix)
            rel_prefix = self._rel_prefix(prefix, op)
            bp = ListOptions(recursive=p.recursive, page_size=p.page_size, token=p.token)
            local = self._local_pagination()
            if local:
                bp.page_size = 1 << 30
                bp.token = ""
            attempt, result = await do_retry_async(
                op, self.cfg.provider, prefix, self._max_attempts, self._base_delay, self._max_delay,
                True, lambda _a: self.backend.list(rel_prefix, bp),
            )
            page: ListPage = result
            items = [it for it in page.items if not it.key.endswith("/")]
            for it in items:
                it.key = user_key(it.key, self._root)
            if local:
                items.sort(key=lambda it: it.key)
                offset = int(p.token) if p.token else 0
                offset = min(max(0, offset), len(items))
                end = min(offset + p.page_size, len(items))
                return ListPage(items=items[offset:end], next_token=str(end) if end < len(items) else "")
            return ListPage(items=items, next_token=page.next_token)
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, prefix, start, 0, attempt, err)

    async def acopy(self, src: str, dst: str) -> None:
        op = "Copy"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            s, d = validate_key(src, self._root), validate_key(dst, self._root)
            self._require(COPY, op, src)
            attempt, _ = await do_retry_async(
                op, self.cfg.provider, src, self._max_attempts, self._base_delay, self._max_delay,
                True, lambda _a: self.backend.copy(s, d, CopyOptions()),
            )
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, src, start, 0, attempt, err)

    async def adelete(self, key: str) -> None:
        op = "Delete"
        start = time.monotonic()
        err: Any = None
        attempt = 0
        try:
            self._check_open(op)
            rel = validate_key(key, self._root)
            self._require(DELETE, op, key)
            try:
                attempt, _ = await do_retry_async(
                    op, self.cfg.provider, key, self._max_attempts, self._base_delay, self._max_delay,
                    True, lambda _a: self.backend.delete(rel),
                )
            except StorageError as exc:
                err = exc
                if exc.code == NOT_FOUND:
                    return
                raise
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, attempt, err)

    async def apresign_get(self, key: str, ttl: float) -> PresignedRequest:
        op = "PresignGet"
        start = time.monotonic()
        err: Any = None
        try:
            self._check_open(op)
            validate_presign_ttl(ttl, self._caps.max_presign_ttl_for())
            rel = validate_key(key, self._root)
            self._require(PRESIGN_GET, op, key)
            req: PresignedRequest = self.backend.presign_get(rel, ttl)
            req.method = req.method or "GET"
            req.expires_at = req.expires_at or self._now()
            return req
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, 1, err)

    async def apresign_put(self, key: str, ttl: float, *, content_type: str | None = None) -> PresignedRequest:
        op = "PresignPut"
        start = time.monotonic()
        err: Any = None
        try:
            self._check_open(op)
            validate_presign_ttl(ttl, self._caps.max_presign_ttl_for())
            rel = validate_key(key, self._root)
            self._require(PRESIGN_PUT, op, key)
            p = PutOptions.from_kwargs(self.cfg, content_type=content_type)
            req: PresignedRequest = self.backend.presign_put(rel, ttl, p)
            req.method = req.method or "PUT"
            req.expires_at = req.expires_at or self._now()
            return req
        except Exception as exc:
            err = exc
            raise
        finally:
            self._observe(op, key, start, 0, 1, err)

    async def aclose(self) -> None:
        if self._closed:
            return
        self._closed = True
        await self.backend.close()

    async def __aenter__(self) -> "AsyncStoreImpl":
        return self

    async def __aexit__(self, *exc: Any) -> None:
        await self.aclose()
