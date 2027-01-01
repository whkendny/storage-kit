"""Normalized cross-language error taxonomy (spec/errors.yaml)."""
from __future__ import annotations

import re
from dataclasses import dataclass, field
from typing import Any

NOT_FOUND = "NotFound"
ACCESS_DENIED = "AccessDenied"
ALREADY_EXISTS = "AlreadyExists"
PRECONDITION_FAILED = "PreconditionFailed"
INVALID_ARGUMENT = "InvalidArgument"
UNSUPPORTED = "Unsupported"
THROTTLED = "Throttled"
TIMEOUT = "Timeout"
INTERNAL = "Internal"
CANCELLED = "Cancelled"
CLOSED = "Closed"

ALL_CODES = (
    NOT_FOUND, ACCESS_DENIED, ALREADY_EXISTS, PRECONDITION_FAILED,
    INVALID_ARGUMENT, UNSUPPORTED, THROTTLED, TIMEOUT, INTERNAL, CANCELLED, CLOSED,
)

TEMPORARY_CODES = frozenset({THROTTLED, TIMEOUT, INTERNAL})

_QUERY_RE = re.compile(r"(\?[^\s]*[=&][^\s]*)")
_SECRET_MARKERS = (
    "authorization", "secret_access_key", "secret_key", "session_token",
    "x-amz-signature", "signature=",
)


def redact_cause(msg: str) -> str:
    msg = _QUERY_RE.sub("?<redacted>", msg)
    low = msg.lower()
    if any(m in low for m in _SECRET_MARKERS):
        return "<redacted>"
    return msg


@dataclass
class StorageError(Exception):
    code: str
    provider: str = ""
    op: str = ""
    key: str = ""
    request_id: str = ""
    temporary: bool = False
    cause: Any = None

    def __post_init__(self) -> None:
        if not self.temporary:
            self.temporary = self.code in TEMPORARY_CODES

    def __str__(self) -> str:
        parts = [
            "storagekit:",
            f"provider={self.provider or '-'}",
            f"op={self.op or '-'}",
            f"code={self.code or INTERNAL}",
        ]
        if self.temporary:
            parts.append("temporary=true")
        if self.request_id:
            parts.append(f"request_id={self.request_id}")
        if self.key:
            parts.append(f"key={self.key}")
        if self.cause is not None:
            parts.append("cause=" + redact_cause(str(self.cause)))
        return " ".join(parts)

    def with_context(self, provider: str, op: str, key: str) -> "StorageError":
        if not self.provider:
            self.provider = provider
        if not self.op:
            self.op = op
        if not self.key:
            self.key = key
        return self


def code_of(err: BaseException | None) -> str:
    if err is None:
        return ""
    if isinstance(err, StorageError):
        return err.code
    if isinstance(err, TimeoutError):
        return TIMEOUT
    if isinstance(err, (CancelledError,)):
        return CANCELLED
    return INTERNAL


class CancelledError(Exception):
    """Raised when an operation is cancelled (mirrors context.Canceled)."""


def as_error(err: BaseException | None) -> StorageError | None:
    return err if isinstance(err, StorageError) else None


def new_error(code: str, provider: str, op: str, key: str, cause: Any = None) -> StorageError:
    return StorageError(code=code, provider=provider, op=op, key=key, cause=cause)


_BACKEND_CODE_MAP = {
    "NotFound": NOT_FOUND,
    "PermissionDenied": ACCESS_DENIED,
    "ConfigInvalid": INVALID_ARGUMENT,
    "AlreadyExists": ALREADY_EXISTS,
    "RateLimited": THROTTLED,
    "ConditionNotMatch": PRECONDITION_FAILED,
    "Unsupported": UNSUPPORTED,
    "IsADirectory": INVALID_ARGUMENT,
    "NotADirectory": INVALID_ARGUMENT,
    "IsSameFile": ALREADY_EXISTS,
    "RangeNotSatisfied": INVALID_ARGUMENT,
    "ChecksumMismatch": INTERNAL,
    "Conflict": INTERNAL,
    "Cancelled": CANCELLED,
    "Unexpected": INTERNAL,
    "Timeout": TIMEOUT,
    "Throttled": THROTTLED,
    "Internal": INTERNAL,
    "InvalidArgument": INVALID_ARGUMENT,
    "AccessDenied": ACCESS_DENIED,
    "PreconditionFailed": PRECONDITION_FAILED,
    "Closed": CLOSED,
}


class BackendCodeError(Exception):
    def __init__(self, code_name: str, message: str = "", retry_after: str = ""):
        super().__init__(f"{code_name} {message}")
        self.code_name = code_name
        self.message = message
        self.retry_after = retry_after


def classify_backend_error(err: BaseException) -> str:
    if isinstance(err, BackendCodeError):
        return _BACKEND_CODE_MAP.get(err.code_name, INTERNAL)
    if isinstance(err, CancelledError):
        return CANCELLED
    if isinstance(err, TimeoutError):
        return TIMEOUT
    msg = str(err).lower()
    if any(m in msg for m in ("notfound", "nosuchkey", "nosuchbucket", "404 ")):
        return NOT_FOUND
    if any(m in msg for m in ("permissiondenied", "accessdenied", "access denied", "signature", "403 ")):
        return ACCESS_DENIED
    if any(m in msg for m in ("conditionnotmatch", "preconditionfailed", "412 ")):
        return PRECONDITION_FAILED
    if any(m in msg for m in ("alreadyexists", "409 ")):
        return ALREADY_EXISTS
    if any(m in msg for m in ("unsupported", "not supported")):
        return UNSUPPORTED
    if any(m in msg for m in ("ratelimited", "slowdown", "throttl", "429 ", "503 ")):
        return THROTTLED
    if any(m in msg for m in ("configinvalid", "invalidargument", "400 ")):
        return INVALID_ARGUMENT
    if "cancel" in msg:
        return CANCELLED
    if "timeout" in msg or "deadline" in msg:
        return TIMEOUT
    return INTERNAL


def normalize(err: BaseException | None, provider: str, op: str, key: str) -> StorageError | None:
    if err is None:
        return None
    if isinstance(err, StorageError):
        return err.with_context(provider, op, key)
    return new_error(classify_backend_error(err), provider, op, key, err)
