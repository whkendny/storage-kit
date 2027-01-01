"""Configuration model, env interpolation and redaction (RFC §7)."""
from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass, field, replace
from typing import Any, Mapping
from urllib.parse import urlparse

import yaml

from .errors import INVALID_ARGUMENT, new_error

REDACTED = "***"
_ENV_RE = re.compile(r"\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}")

KNOWN_PROVIDERS = frozenset({
    "cos", "csp", "obs", "oss", "eos", "s3", "minio", "ceph-rgw", "fs", "memory",
})
ENDPOINT_REQUIRED = frozenset({"csp", "eos", "minio", "ceph-rgw"})


@dataclass
class Credentials:
    access_key_id: str
    secret_access_key: str
    session_token: str = ""

    def __repr__(self) -> str:
        return "Credentials(access_key_id='***', secret_access_key='***', session_token='***')"

    __str__ = __repr__

    def to_dict(self) -> dict[str, str]:
        return {
            "access_key_id": REDACTED,
            "secret_access_key": REDACTED,
            "session_token": REDACTED,
        }


@dataclass
class StoreOptions:
    part_size: int | None = None
    concurrency: int | None = None
    max_attempts: int | None = None
    allow_ambient_credentials: bool = False
    disable_list_objects_v2: bool = False
    ca_file: str = ""
    log_key: bool = False
    max_presign_ttl_seconds: int | None = None


@dataclass
class StoreConfig:
    provider: str
    credentials: Credentials
    bucket: str = ""
    region: str = ""
    endpoint: str = ""
    root: str = ""
    addressing: str = "auto"
    options: StoreOptions = field(default_factory=StoreOptions)

    def __repr__(self) -> str:
        return (
            f"StoreConfig(provider={self.provider!r}, bucket={self.bucket!r}, "
            f"region={self.region!r}, endpoint={self.endpoint!r}, "
            f"root={self.root!r}, credentials={self.credentials!r})"
        )

    __str__ = __repr__

    def to_dict(self) -> dict[str, Any]:
        return {
            "provider": self.provider,
            "bucket": self.bucket,
            "region": self.region,
            "endpoint": self.endpoint,
            "root": self.root,
            "addressing": self.addressing,
            "credentials": self.credentials.to_dict(),
            "options": {
                "part_size": self.options.part_size,
                "concurrency": self.options.concurrency,
                "max_attempts": self.options.max_attempts,
                "allow_ambient_credentials": self.options.allow_ambient_credentials,
                "disable_list_objects_v2": self.options.disable_list_objects_v2,
                "log_key": self.options.log_key,
            },
        }

    def redacted(self) -> "StoreConfig":
        return replace(self, credentials=Credentials(REDACTED, REDACTED, REDACTED))

    def validate(self) -> None:
        fail = lambda msg: new_error(INVALID_ARGUMENT, self.provider, "Config", "", msg)
        if self.provider not in KNOWN_PROVIDERS:
            raise fail(f"unknown provider {self.provider!r}")
        if self.provider not in ("fs", "memory") and not self.bucket:
            raise fail(f"bucket is required for provider {self.provider}")
        if self.addressing not in ("auto", "path", "virtual"):
            raise fail(f"invalid addressing {self.addressing!r}")
        if self.endpoint:
            u = urlparse(self.endpoint)
            if u.scheme not in ("http", "https") or not u.netloc or u.username or u.query or u.fragment or u.path not in ("", "/"):
                raise fail("endpoint must not contain credentials, bucket path, query or fragment")
        if self.provider in ENDPOINT_REQUIRED and not self.endpoint:
            raise fail(f"endpoint is required for provider {self.provider}")
        if self.provider == "cos" and not self.endpoint and not self.region:
            raise fail("region or endpoint is required for provider cos")
        if "${" in self.credentials.access_key_id or "${" in self.credentials.secret_access_key:
            raise fail("unresolved credential interpolation")
        if not self.credentials.access_key_id or not self.credentials.secret_access_key:
            raise fail("credentials.access_key_id and credentials.secret_access_key are required")
        if self.options.max_attempts is not None and not (1 <= self.options.max_attempts <= 5):
            raise fail("max_attempts must be 1..5")
        if self.options.concurrency is not None and not (1 <= self.options.concurrency <= 64):
            raise fail("concurrency must be 1..64")


@dataclass
class ConfigFile:
    version: int
    stores: dict[str, StoreConfig]
    default: str = ""

    def get(self, name: str | None = None) -> StoreConfig:
        target = name or self.default
        if not target or target not in self.stores:
            raise new_error(INVALID_ARGUMENT, "", "Config", "", f"store {target!r} not found")
        return self.stores[target]


def interpolate_env(s: str, lookup: Any = os.environ.get) -> str:
    first_err: list[Exception] = []

    def repl(match: re.Match[str]) -> str:
        name, default = match.group(1), match.group(2)
        val = lookup(name)
        if val is not None:
            return val
        if ":-" in match.group(0):
            return default or ""
        if not first_err:
            first_err.append(new_error(INVALID_ARGUMENT, "", "Config", "", f"environment variable {name} is not set"))
        return ""

    out = _ENV_RE.sub(repl, s)
    if first_err:
        raise first_err[0]
    return out


def _parse_size(value: Any) -> int:
    if isinstance(value, int):
        return value
    s = str(value).strip()
    units = (("GiB", 1 << 30), ("MiB", 1 << 20), ("KiB", 1 << 10), ("G", 1 << 30), ("M", 1 << 20), ("K", 1 << 10))
    for suffix, mult in units:
        if s.endswith(suffix):
            return int(s[: -len(suffix)]) * mult
    return int(s)


def _store_from_mapping(data: Mapping[str, Any]) -> StoreConfig:
    creds = data.get("credentials") or {}
    opts = data.get("options") or {}
    part_size = _parse_size(opts["part_size"]) if opts.get("part_size") is not None else None
    cfg = StoreConfig(
        provider=str(data.get("provider", "")),
        bucket=str(data.get("bucket", "") or ""),
        region=str(data.get("region", "") or ""),
        endpoint=str(data.get("endpoint", "") or ""),
        root=str(data.get("root", "") or ""),
        addressing=str(data.get("addressing", "auto") or "auto"),
        credentials=Credentials(
            access_key_id=interpolate_env(str(creds.get("access_key_id", ""))),
            secret_access_key=interpolate_env(str(creds.get("secret_access_key", ""))),
            session_token=interpolate_env(str(creds.get("session_token", ""))),
        ),
        options=StoreOptions(
            part_size=part_size,
            concurrency=opts.get("concurrency"),
            max_attempts=opts.get("max_attempts"),
            allow_ambient_credentials=bool(opts.get("allow_ambient_credentials", False)),
            disable_list_objects_v2=bool(opts.get("disable_list_objects_v2", False)),
            ca_file=str(opts.get("ca_file", "") or ""),
            log_key=bool(opts.get("log_key", False)),
            max_presign_ttl_seconds=opts.get("max_presign_ttl_seconds"),
        ),
    )
    cfg.validate()
    return cfg


def parse_config(data: str | bytes) -> ConfigFile:
    try:
        doc = yaml.safe_load(data)
    except yaml.YAMLError as exc:
        raise new_error(INVALID_ARGUMENT, "", "Config", "", str(exc)) from exc
    if not isinstance(doc, dict):
        raise new_error(INVALID_ARGUMENT, "", "Config", "", "config must be a mapping")
    if doc.get("version") != 1:
        raise new_error(INVALID_ARGUMENT, "", "Config", "", f"unsupported version {doc.get('version')}")
    stores = doc.get("stores")
    if not isinstance(stores, dict) or not stores:
        raise new_error(INVALID_ARGUMENT, "", "Config", "", "stores must be a non-empty mapping")
    default = str(doc.get("default", "") or "")
    parsed = {name: _store_from_mapping(cfg) for name, cfg in stores.items()}
    if default and default not in parsed:
        raise new_error(INVALID_ARGUMENT, "", "Config", "", f"default store {default!r} not found")
    return ConfigFile(version=1, stores=parsed, default=default)


def load_config(file: Any) -> ConfigFile:
    return parse_config(file.read())


def load_file(path: str | os.PathLike[str]) -> ConfigFile:
    with open(path, encoding="utf-8") as f:
        return load_config(f)


def to_json(cfg: StoreConfig) -> str:
    return json.dumps(cfg.to_dict(), ensure_ascii=False)
