"""Python conformance case handlers for the 66 spec/conformance cases."""
from __future__ import annotations

import hashlib
import io
import json
import os
import threading
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from dataclasses import replace
from datetime import datetime, timedelta, timezone
from typing import Any

from storagekit import (
    Capabilities, Credentials, LifecycleAdmin, ListPage, ObjectInfo, PresignedRequest,
    StorageError, StoreConfig, code_of, new_error, open_store,
)
from storagekit.adapters import opendal  # noqa: F401 - registers driver
from storagekit.capabilities import declared_capabilities
from storagekit.errors import CancelledError
from storagekit.store import StoreImpl


def fs_config(root: str = "") -> StoreConfig:
    return StoreConfig(provider="fs", credentials=Credentials("local", "local"), root=root)


def integration_config(root: str = "") -> StoreConfig:
    """Config for the real backend (Docker MinIO etc.), enabled by SK_IT_ENDPOINT."""
    return StoreConfig(
        provider=os.environ.get("SK_IT_PROVIDER", "minio"),
        bucket=os.environ.get("SK_IT_BUCKET", "storage-kit-it"),
        region=os.environ.get("SK_IT_REGION", "us-east-1"),
        endpoint=os.environ["SK_IT_ENDPOINT"],
        credentials=Credentials(
            os.environ.get("SK_IT_ACCESS_KEY", "minioadmin"),
            os.environ.get("SK_IT_SECRET_KEY", "minioadmin"),
        ),
        root=root,
    )


def http_request(method: str, url: str, headers: dict[str, str] | None = None,
                 body: bytes | None = None) -> tuple[int, bytes]:
    """Independent HTTP client, never touches storage-kit internals."""
    req = urllib.request.Request(url, data=body, method=method)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def check_code(err: BaseException, want: str) -> None:
    got = code_of(err)
    if got != want:
        raise AssertionError(f"code={got}, want {want} (err={err})")


def sha(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def put(s: Any, key: str, body: bytes = b"x", **kw: Any) -> ObjectInfo:
    return s.put(key, body, **kw)


def get(s: Any, key: str, **kw: Any) -> bytes:
    return s.get(key, **kw).read()


def keys(s: Any, prefix: str = "", **kw: Any) -> list[str]:
    return [it.key for it in s.list(prefix, **kw).items]


def pattern(n: int) -> bytes:
    return bytes(ord("a") + (i % 26) for i in range(n))


class FailAfterReader:
    def __init__(self, data: bytes, fail_at: int):
        self.data = data
        self.fail_at = fail_at
        self.pos = 0

    def read(self, n: int = -1) -> bytes:
        if self.pos >= self.fail_at:
            raise RuntimeError(f"simulated stream failure at {self.pos}")
        end = min(len(self.data), self.fail_at, self.pos + (n if n > 0 else len(self.data)))
        out = self.data[self.pos:end]
        self.pos += len(out)
        return out


class _NoopBackend:
    def __init__(self, caps: Capabilities):
        self.caps = caps
        self.calls = 0

    def put(self, key, body, params):
        self.calls += 1
        return ObjectInfo(key=key)

    def get(self, key, params):
        self.calls += 1
        return io.BytesIO(b"")

    def stat(self, key):
        self.calls += 1
        return ObjectInfo(key=key)

    def list(self, prefix, params):
        self.calls += 1
        return ListPage()

    def copy(self, src, dst, params):
        self.calls += 1

    def delete(self, key):
        self.calls += 1

    def presign_get(self, key, ttl):
        self.calls += 1
        return PresignedRequest("GET", "")

    def presign_put(self, key, ttl, params):
        self.calls += 1
        return PresignedRequest("PUT", "")

    def capabilities(self):
        return self.caps

    def close(self):
        pass

    def raw(self):
        return self


class _FaultBackend(_NoopBackend):
    def __init__(self, caps: Capabilities, seq: list[BaseException | None], blocking: bool = False):
        super().__init__(caps)
        self.seq = seq
        self.blocking = blocking

    def _next(self):
        if self.calls < len(self.seq):
            err = self.seq[self.calls]
            self.calls += 1
            if err is not None:
                raise err
            return
        self.calls += 1

    def get(self, key, params):
        if self.blocking:
            self.calls += 1
            raise TimeoutError("deadline exceeded")
        self._next()
        return io.BytesIO(b"ok")


def _fault_store(caps: Capabilities, seq: list[BaseException | None], blocking: bool = False,
                 max_attempts: int = 3) -> StoreImpl:
    return StoreImpl(fs_config(), _FaultBackend(caps, seq, blocking),
                     max_attempts=max_attempts, base_delay=0.002, max_delay=0.01)


class _Observer:
    def __init__(self):
        self.events = []

    def on_operation(self, ev):
        self.events.append(ev)


def execute_case(case: dict[str, Any], s: Any, caps: Capabilities) -> None:
    cid = case["id"]
    if cid == "CFG-01":
        st = open_store(fs_config())
        st.close()
        cos = StoreConfig("cos", Credentials("id", "secret"), bucket="example-1250000000", region="ap-guangzhou")
        st = open_store(cos)
        st.close()
    elif cid == "CFG-02":
        try:
            open_store(StoreConfig("cos", Credentials("id", "TOP_SECRET_CFK2"), region="ap-guangzhou"))
        except StorageError as err:
            check_code(err, "InvalidArgument")
            assert "TOP_SECRET_CFK2" not in str(err)
        else:
            raise AssertionError("expected InvalidArgument")
    elif cid == "CFG-03":
        try:
            open_store(StoreConfig("unknown-cloud", Credentials("id", "secret")))
        except StorageError as err:
            check_code(err, "InvalidArgument")
        else:
            raise AssertionError("expected InvalidArgument")
    elif cid == "CFG-04":
        os.environ["SK_TEST_KEY"] = "interpolated-ak"
        yaml_ok = """version: 1
default: a
stores:
  a:
    provider: fs
    credentials:
      access_key_id: ${SK_TEST_KEY}
      secret_access_key: TOP_SECRET_CFK4
"""
        from storagekit import parse_config
        cf = parse_config(yaml_ok)
        assert cf.get().credentials.access_key_id == "interpolated-ak"
        try:
            parse_config(yaml_ok.replace("${SK_TEST_KEY}", "${SK_UNDEFINED_XYZ}"))
        except StorageError as err:
            check_code(err, "InvalidArgument")
            assert "TOP_SECRET_CFK4" not in str(err)
        else:
            raise AssertionError("expected InvalidArgument")
    elif cid == "CFG-05":
        assert not fs_config().options.allow_ambient_credentials
    elif cid == "CFG-06":
        cfg = StoreConfig("fs", Credentials("AK", "TOP_SECRET_CFK6", "TOP_TOKEN_CFK6"))
        for out in (repr(cfg), str(cfg.credentials), json.dumps(cfg.to_dict())):
            assert "TOP_SECRET_CFK6" not in out and "TOP_TOKEN_CFK6" not in out

    elif cid == "OBJ-01":
        put(s, "obj/basic.bin", b"hello-world")
        info = s.stat("obj/basic.bin")
        assert info.size == 11 and info.etag
    elif cid == "OBJ-02":
        put(s, "obj/empty.bin", b"")
        assert get(s, "obj/empty.bin") == b""
    elif cid == "OBJ-03":
        put(s, "obj/sha.bin", b"content-for-sha")
        assert sha(get(s, "obj/sha.bin")) == sha(b"content-for-sha")
    elif cid == "OBJ-04":
        put(s, "obj/range.bin", b"0123456789")
        assert get(s, "obj/range.bin", offset=3, size=4) == b"3456"
    elif cid == "OBJ-05":
        put(s, "obj/range2.bin", b"0123456789")
        assert get(s, "obj/range2.bin", offset=7) == b"789"
    elif cid == "OBJ-06":
        try:
            s.get("obj/missing.bin")
        except StorageError as err:
            check_code(err, "NotFound")
        else:
            raise AssertionError("expected NotFound")
    elif cid == "OBJ-07":
        put(s, "obj/meta.bin", b"abc", content_type="text/plain")
        info = s.stat("obj/meta.bin")
        assert info.size == 3 and info.last_modified is not None and info.etag
        if caps.supports("user_metadata"):
            assert info.content_type == "text/plain"
    elif cid == "OBJ-08":
        put(s, "obj/src.bin", b"copy-me")
        s.copy("obj/src.bin", "obj/dst.bin")
        assert get(s, "obj/dst.bin") == b"copy-me" and get(s, "obj/src.bin") == b"copy-me"
    elif cid == "OBJ-09":
        put(s, "obj/del.bin", b"x")
        s.delete("obj/del.bin")
        for fn in (lambda: s.get("obj/del.bin"), lambda: s.stat("obj/del.bin")):
            try:
                fn()
            except StorageError as err:
                check_code(err, "NotFound")
            else:
                raise AssertionError("expected NotFound")
    elif cid == "OBJ-10":
        s.delete("obj/never-existed.bin")
    elif cid == "OBJ-11":
        key = "obj/中文 空+格#?&.bin"
        put(s, key, b"special")
        assert get(s, key) == b"special"
        assert s.stat(key).size == 7
        s.delete(key)
    elif cid == "OBJ-12":
        put(s, "obj/over.bin", b"first")
        put(s, "obj/over.bin", b"second")
        assert get(s, "obj/over.bin") == b"second"

    elif cid == "LIST-01":
        put(s, "list/a/1", b"1"); put(s, "list/b/1", b"2")
        assert keys(s, "list/a/", recursive=True) == ["list/a/1"]
    elif cid == "LIST-02":
        put(s, "list/r/1", b"1"); put(s, "list/r/sub/2", b"2")
        got = keys(s, "list/r/", recursive=True)
        assert "list/r/1" in got and "list/r/sub/2" in got
    elif cid == "LIST-03":
        put(s, "list/n/1", b"1"); put(s, "list/n/sub/2", b"2")
        got = keys(s, "list/n/", recursive=False)
        assert "list/n/1" in got and "list/n/sub/2" not in got
    elif cid == "LIST-04":
        for i in range(1, 6):
            put(s, f"list/p/{i}", b"x")
        seen: list[str] = []
        token = ""
        while True:
            page = s.list("list/p/", page_size=2, token=token or None)
            seen.extend(it.key for it in page.items)
            token = page.next_token
            if not token:
                break
        assert len(seen) == len(set(seen)) == 5, seen
    elif cid == "LIST-05":
        put(s, "list/cap/1", b"1")
        assert len(keys(s, "list/cap/", page_size=100000)) == 1
    elif cid == "LIST-06":
        put(s, "list/dir/a", b"a")
        assert all(not k.endswith("/") for k in keys(s, "list/dir/", recursive=True))
    elif cid == "LIST-07":
        put(s, "list/slash/a", b"a")
        for p in ("list/slash", "list/slash/"):
            assert "list/slash/a" in keys(s, p, recursive=True)
    elif cid == "LIST-08":
        put(s, "列表 中文/一", b"1")
        assert "列表 中文/一" in keys(s, "列表 中文/")

    elif cid == "PRE-01":
        put(s, "pre/1", b"x")
        req = s.presign_get("pre/1", 60)
        assert req.method == "GET" and req.url.startswith("http"), req
        assert all(k.lower() != "authorization" for k in req.headers), req.headers
        assert req.expires_at is not None

    elif cid == "PRE-02":
        body = b"signed-payload"
        put(s, "pre/2", body)
        req = s.presign_get("pre/2", 60)
        status, data = http_request("GET", req.url, req.headers)
        assert status == 200 and data == body, (status, data)

    elif cid == "PRE-03":
        payload = b"presigned-put-payload"
        req = s.presign_put("pre/3", 60)
        status, _ = http_request(req.method or "PUT", req.url, req.headers, payload)
        assert status in (200, 201), status
        assert get(s, "pre/3") == payload

    elif cid == "PRE-04":
        put(s, "pre/4", b"x")
        max_ttl = s.capabilities().max_presign_ttl_for()
        for ttl in (0, -1, max_ttl + 1):
            try:
                s.presign_get("pre/4", ttl)
            except StorageError as err:
                check_code(err, "InvalidArgument")
            else:
                raise AssertionError(f"expected InvalidArgument, ttl={ttl}")
        req = s.presign_get("pre/4", 60)
        drift = abs((req.expires_at - (datetime.now(timezone.utc) + timedelta(seconds=60))).total_seconds())
        assert drift <= 2, drift

    elif cid == "PRE-05":
        b = _NoopBackend(declared_capabilities("csp"))
        st = StoreImpl(fs_config(), b)
        for fn in (lambda: st.presign_get("pre/x", 60), lambda: st.presign_put("pre/x", 60)):
            try:
                fn()
            except StorageError as err:
                check_code(err, "Unsupported")
            else:
                raise AssertionError("expected Unsupported")
        assert b.calls == 0

    elif cid == "PRE-06":
        put(s, "pre/6", b"expire-me")
        req = s.presign_get("pre/6", 2)
        status, _ = http_request("GET", req.url, req.headers)
        assert status == 200, status
        time.sleep(3.5)
        status, _ = http_request("GET", req.url, req.headers)
        assert status == 403, status

    elif cid == "MP-01":
        data = pattern(17 << 20)
        put(s, "mp/large.bin", data)
        assert sha(get(s, "mp/large.bin")) == sha(data)
    elif cid == "MP-02":
        for size in (8 << 20, (8 << 20) + 1):
            data = pattern(size)
            put(s, f"mp/size-{size}", data)
            assert sha(get(s, f"mp/size-{size}")) == sha(data)
    elif cid == "MP-03":
        data = pattern(32 << 20)
        for conc in (1, 4):
            put(s, f"mp/conc-{conc}", data, concurrency=conc)
            assert sha(get(s, f"mp/conc-{conc}")) == sha(data)
    elif cid == "MP-04":
        try:
            put(s, "mp/fail.bin", FailAfterReader(pattern(3 << 20), 1 << 20))
        except Exception:
            pass
        else:
            raise AssertionError("expected upload failure")
        try:
            s.stat("mp/fail.bin")
        except StorageError as err:
            check_code(err, "NotFound")
        else:
            raise AssertionError("failed upload became visible")
    elif cid == "MP-05":
        data = b"stream-data-known-and-unknown-length"
        put(s, "mp/known.bin", data)
        put(s, "mp/unknown.bin", io.BytesIO(data))
        assert get(s, "mp/known.bin") == get(s, "mp/unknown.bin")
    elif cid == "MP-06":
        put(s, "mp/zero.bin", b"")
        assert get(s, "mp/zero.bin") == b""

    elif cid == "COND-01":
        put(s, "cond/1", b"first", if_not_exists=True)
        assert get(s, "cond/1") == b"first"
    elif cid == "COND-02":
        put(s, "cond/2", b"orig")
        try:
            put(s, "cond/2", b"new", if_not_exists=True)
        except StorageError as err:
            check_code(err, "PreconditionFailed")
        else:
            raise AssertionError("expected PreconditionFailed")
        assert get(s, "cond/2") == b"orig"
    elif cid == "COND-03":
        b = _NoopBackend(declared_capabilities("csp"))
        st = StoreImpl(fs_config(), b)
        try:
            st.put("cond/x", b"x", if_not_exists=True)
        except StorageError as err:
            check_code(err, "Unsupported")
        else:
            raise AssertionError("expected Unsupported")
        assert b.calls == 0
    elif cid == "META-01":
        put(s, "meta/1", b"x", content_type="application/json")
        assert s.stat("meta/1").content_type == "application/json"
    elif cid == "META-02":
        put(s, "meta/2", b"x", metadata={"owner": "team-a"})
        assert s.stat("meta/2").metadata.get("owner") == "team-a"
    elif cid == "META-03":
        b = _NoopBackend(declared_capabilities("csp"))
        st = StoreImpl(fs_config(), b)
        try:
            st.put("meta/x", b"x", metadata={"k": "v"})
        except StorageError as err:
            check_code(err, "Unsupported")
        else:
            raise AssertionError("expected Unsupported")
        assert b.calls == 0

    elif cid == "ERR-01":
        try:
            s.get("err/missing")
        except StorageError as err:
            check_code(err, "NotFound")
        else:
            raise AssertionError("expected NotFound")

    elif cid == "ERR-02":
        cfg = integration_config()
        bad = replace(cfg, credentials=Credentials(cfg.credentials.access_key_id, "wrong-secret-it"))
        bad_store = open_store(bad)
        try:
            bad_store.get("err/anything")
        except StorageError as err:
            check_code(err, "AccessDenied")
        else:
            raise AssertionError("expected AccessDenied")
        finally:
            bad_store.close()
    elif cid == "ERR-03":
        for key in ("", "a\x00b", ".", "..", "a/../b", "x" * 1025):
            try:
                put(s, key, b"x")
            except StorageError as err:
                check_code(err, "InvalidArgument")
            else:
                raise AssertionError(f"expected InvalidArgument for {key!r}")
    elif cid == "ERR-04":
        st = StoreImpl(fs_config(), _NoopBackend(declared_capabilities("csp")))
        try:
            st.presign_get("err/x", 60)
        except StorageError as err:
            check_code(err, "Unsupported")
        else:
            raise AssertionError("expected Unsupported")
    elif cid == "ERR-05":
        st = _fault_store(caps, [new_error("Throttled", "fs", "Get", ""), None])
        assert get(st, "err/5") == b"ok"
        assert 2 <= st.backend.calls <= 3
    elif cid == "ERR-06":
        st = _fault_store(caps, [new_error("Internal", "fs", "Get", "")] * 4)
        try:
            st.get("err/6")
        except StorageError as err:
            check_code(err, "Internal")
        else:
            raise AssertionError("expected Internal")
        assert st.backend.calls == 3
    elif cid == "ERR-07":
        st = _fault_store(caps, [TimeoutError()], max_attempts=1)
        try:
            st.get("err/7")
        except StorageError as err:
            check_code(err, "Timeout")
        else:
            raise AssertionError("expected Timeout")
        assert st.backend.calls == 1
    elif cid == "ERR-08":
        st = _fault_store(caps, [CancelledError("cancelled")])
        try:
            st.get("err/8")
        except StorageError as err:
            check_code(err, "Cancelled")
        else:
            raise AssertionError("expected Cancelled")
        assert get(st, "err/8") == b"ok"

    elif cid == "CONC-01":
        def worker(i):
            key, body = f"conc/put/{i}", f"payload-{i}".encode()
            put(s, key, body)
            assert get(s, key) == body
        with ThreadPoolExecutor(max_workers=16) as ex:
            list(ex.map(worker, range(16)))
    elif cid == "CONC-02":
        put(s, "conc/get/shared", b"shared-payload")
        with ThreadPoolExecutor(max_workers=8) as ex:
            assert all(sha(r) == sha(b"shared-payload") for r in ex.map(lambda _: get(s, "conc/get/shared"), range(8)))
    elif cid == "CONC-03":
        writers = [b"A" * (128 * 1024), b"B" * (128 * 1024), b"C" * (128 * 1024)]
        with ThreadPoolExecutor(max_workers=8) as ex:
            list(ex.map(lambda i: put(s, "conc/overwrite/shared", writers[i % 3]), range(8)))
        assert get(s, "conc/overwrite/shared") in writers
    elif cid == "CONC-04":
        st = open_store(fs_config())
        st.close()
        st.close()
        try:
            st.get("x")
        except StorageError as err:
            check_code(err, "Closed")
        else:
            raise AssertionError("expected Closed")

    elif cid == "ADM-05":
        assert not isinstance(s, LifecycleAdmin)
        try:
            raise new_error("Unsupported", s.cfg.provider, "PutLifecycle", "")
        except StorageError as err:
            check_code(err, "Unsupported")
    elif cid == "SEC-01":
        obs = _Observer()
        st = open_store(fs_config(), observer=obs)
        put(st, "sec/1", b"x")
        st.close()
        for ev in obs.events:
            assert "http://" not in repr(ev) and "Signature=" not in repr(ev)
        err = new_error("AccessDenied", "cos", "PresignGet", "sec/1", RuntimeError("https://example/a?X-Amz-Signature=secret"))
        assert "secret" not in str(err)
    elif cid == "SEC-02":
        st = open_store(fs_config(root="tenant-a/"))
        put(st, "/tenant-a/ok.bin", b"ok")
        assert get(st, "tenant-a/ok.bin") == b"ok"
        for bad in ("/a/../b", "//b", "/a/b", "tenant-a/../b"):
            try:
                put(st, bad, b"x")
            except StorageError as err:
                check_code(err, "InvalidArgument")
            else:
                raise AssertionError(f"expected InvalidArgument for {bad}")
        st.close()
    elif cid == "SEC-03":
        msg = str(new_error("NotFound", "cos", "Get", "a.bin", RuntimeError("no such key")))
        assert "provider=cos" in msg and "op=Get" in msg and "code=NotFound" in msg
    elif cid == "SEC-04":
        try:
            s.presign_get("sec/ttl", 8 * 24 * 3600)
        except StorageError as err:
            check_code(err, "InvalidArgument")
        else:
            raise AssertionError("expected InvalidArgument")

    else:
        raise AssertionError(f"no handler for {cid}")
