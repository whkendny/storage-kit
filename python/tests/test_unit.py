"""Unit tests for config, keys, errors, retry, observer, async API and spec sync."""
from __future__ import annotations

import asyncio
import json
from pathlib import Path

import pytest
import yaml

import storagekit as sk
from storagekit.adapters import opendal
from storagekit.errors import BackendCodeError, CancelledError, classify_backend_error, normalize
from storagekit.keys import normalize_root, user_key, validate_key
from storagekit.store import StoreImpl

SPEC = Path(__file__).resolve().parents[2] / "spec"


def fs_cfg():
    return sk.StoreConfig("fs", sk.Credentials("local", "local"))


def test_spec_consistency():
    caps_doc = yaml.safe_load((SPEC / "capabilities.yaml").read_text(encoding="utf-8"))
    assert list(caps_doc["capabilities"]) == list(sk.ALL_CAPABILITIES)
    for provider, prof in caps_doc["profiles"].items():
        declared = sk.declared_capabilities(provider)
        for cap in sk.ALL_CAPABILITIES:
            assert declared.supports(cap) == bool(prof.get(cap, False)), (provider, cap)
    err_doc = yaml.safe_load((SPEC / "errors.yaml").read_text(encoding="utf-8"))
    for code, definition in err_doc["codes"].items():
        e = sk.new_error(code, "test", "Op", "")
        assert e.temporary == definition["retryable"]
    cases = []
    for f in (SPEC / "conformance").glob("*.yaml"):
        cases.extend(yaml.safe_load(f.read_text(encoding="utf-8"))["cases"])
    assert len(cases) == 66 and len({c["id"] for c in cases}) == 66


def test_config_interpolation_and_redaction(monkeypatch):
    monkeypatch.setenv("SK_UNIT_KEY", "interpolated")
    doc = """version: 1
default: a
stores:
  a:
    provider: cos
    bucket: example-1250000000
    region: ap-guangzhou
    credentials:
      access_key_id: ${SK_UNIT_KEY}
      secret_access_key: TOP_SECRET_UNIT
"""
    cf = sk.parse_config(doc)
    assert cf.get().credentials.access_key_id == "interpolated"
    for out in (repr(cf.get()), str(cf.get().credentials), sk.to_json(cf.get())):
        assert "TOP_SECRET_UNIT" not in out
    with pytest.raises(sk.StorageError) as exc:
        sk.parse_config(doc.replace("${SK_UNIT_KEY}", "${SK_UNDEFINED_UNIT}"))
    assert sk.code_of(exc.value) == "InvalidArgument"
    assert "TOP_SECRET_UNIT" not in str(exc.value)
    with pytest.raises(sk.StorageError):
        sk.parse_config(doc.replace("version: 1", "version: 2"))
    with pytest.raises(sk.StorageError):
        sk.StoreConfig("cos", sk.Credentials("ak", "sk"), region="ap-guangzhou").validate()


def test_key_validation():
    assert validate_key("/tenant-a/a.txt", "/tenant-a/") == "a.txt"
    assert validate_key("tenant-a/sub/b.txt", "tenant-a/") == "sub/b.txt"
    assert user_key("a.txt", "/tenant-a/") == "tenant-a/a.txt"
    assert normalize_root("/") == ""
    for bad in ("", "a\x00b", ".", "..", "a/../b", "//b", "/a/b", "x" * 1025):
        with pytest.raises(sk.StorageError) as exc:
            validate_key(bad, "/tenant-a/")
        assert sk.code_of(exc.value) == "InvalidArgument"


def test_error_classification_and_redaction():
    assert classify_backend_error(BackendCodeError("ConditionNotMatch")) == "PreconditionFailed"
    assert classify_backend_error(BackendCodeError("RateLimited")) == "Throttled"
    assert classify_backend_error(CancelledError()) == "Cancelled"
    err = sk.new_error("AccessDenied", "cos", "Get", "a.bin",
                       RuntimeError("GET https://cos.example/a?X-Amz-Signature=abcdef Authorization=secret"))
    assert "abcdef" not in str(err) and "Authorization=secret" not in str(err)
    assert "provider=cos op=Get code=AccessDenied" in str(err)


def test_retry_and_observer():
    class Backend:
        def __init__(self):
            self.calls = 0
            self.caps = sk.declared_capabilities("cos")

        def get(self, key, params):
            self.calls += 1
            if self.calls == 1:
                raise sk.new_error("Throttled", "cos", "Get", key)
            import io
            return io.BytesIO(b"ok")

        def capabilities(self):
            return self.caps

        def raw(self):
            return self

        def close(self):
            pass

    class Obs:
        def __init__(self):
            self.events = []

        def on_operation(self, ev):
            self.events.append(ev)

    obs = Obs()
    b = Backend()
    s = StoreImpl(sk.StoreConfig("cos", sk.Credentials("ak", "sk"), bucket="b", region="r"),
                  b, observer=obs, max_attempts=3, base_delay=0.002, max_delay=0.01)
    assert s.get("a.bin").read() == b"ok"
    assert b.calls == 2 and obs.events[0].attempt == 2 and obs.events[0].code == ""
    assert len(obs.events[0].key_hash) == 16
    s.close()
    s.close()
    with pytest.raises(sk.StorageError) as exc:
        s.get("a.bin")
    assert sk.code_of(exc.value) == "Closed"


def test_open_builder_options():
    cfg = sk.StoreConfig("cos", sk.Credentials("AK", "SK", "TOK"), bucket="example-1250000000", region="ap-guangzhou")
    opts = opendal.build_operator_config(cfg)
    assert opts["secret_id"] == "AK" and opts["secret_key"] == "SK"
    assert opts["security_token"] == "TOK" and "region" not in opts
    assert opts["endpoint"] == "https://cos.ap-guangzhou.myqcloud.com"
    assert opts["disable_config_load"] is True
    oss = opendal.build_operator_config(sk.StoreConfig("oss", sk.Credentials("AK", "SK"), bucket="b", region="oss-cn-hangzhou"))
    assert oss["access_key_secret"] == "SK"
    with pytest.raises(sk.StorageError):
        opendal.build_operator_config(sk.StoreConfig(
            "ceph-rgw", sk.Credentials("AK", "SK"), bucket="b",
            endpoint="http://10.0.0.1:7480", addressing="virtual"))
    assert not sk.declared_capabilities("csp").list()


def test_tos_endpoint_template_and_virtual_host():
    """TOS 缺省 endpoint 模板与 virtual-hosted style 必须与 Go 对齐。"""
    cfg = sk.StoreConfig("tos", sk.Credentials("AK", "SK"), bucket="b", region="cn-beijing")
    opts = opendal.build_operator_config(cfg)
    assert opts["endpoint"] == "https://tos-cn-beijing.volces.com"
    assert opts["enable_virtual_host_style"] is True
    # 显式 endpoint 时仍走 virtual（TOS 强制）
    opts2 = opendal.build_operator_config(sk.StoreConfig(
        "tos", sk.Credentials("AK", "SK"), bucket="b",
        endpoint="https://custom-tos.example.com"))
    assert opts2["enable_virtual_host_style"] is True
    # 但 virtual 不能用字面 IP endpoint
    with pytest.raises(sk.StorageError):
        opendal.build_operator_config(sk.StoreConfig(
            "tos", sk.Credentials("AK", "SK"), bucket="b",
            endpoint="http://10.0.0.5:8080"))


def test_is_literal_ip():
    """只把真正的 IP 当字面 IP，带端口的域名不能误判。"""
    assert opendal._is_literal_ip("http://10.0.0.1:7480") is True
    assert opendal._is_literal_ip("10.0.0.1") is True
    assert opendal._is_literal_ip("https://example.com:8080") is False
    assert opendal._is_literal_ip("https://tos-cn-beijing.volces.com") is False


def test_async_store(tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    cfg = fs_cfg()

    async def run():
        s = sk.open_async_store(cfg)
        await s.aput("async/a.bin", b"hello-async")
        assert (await s.aget("async/a.bin")).read() == b"hello-async"
        assert (await s.astat("async/a.bin")).size == 11
        assert [it.key for it in (await s.alist("async/")).items] == ["async/a.bin"]
        await s.acopy("async/a.bin", "async/b.bin")
        assert (await s.aget("async/b.bin")).read() == b"hello-async"
        await s.adelete("async/a.bin")
        await s.adelete("async/a.bin")
        await s.aclose()
        await s.aclose()
        with pytest.raises(sk.StorageError) as exc:
            await s.aget("async/b.bin")
        assert sk.code_of(exc.value) == "Closed"

    asyncio.run(run())
