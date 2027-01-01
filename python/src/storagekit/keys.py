"""Key validation and root confinement (RFC §13.2)."""
from __future__ import annotations

import posixpath

from .errors import INVALID_ARGUMENT, new_error


def normalize_root(root: str | None) -> str:
    root = (root or "").strip()
    if not root or root == "/":
        return ""
    root = root.lstrip("/").rstrip("/")
    return root + "/" if root else ""


def validate_key(key: str, root: str | None = None) -> str:
    """Return the backend-relative key after validating UTF-8, length and root."""
    if not key or len(key.encode("utf-8")) > 1024 or "\x00" in key:
        raise new_error(INVALID_ARGUMENT, "", "ValidateKey", "", "invalid key length, encoding or NUL")
    try:
        key.encode("utf-8")
    except UnicodeEncodeError as exc:
        raise new_error(INVALID_ARGUMENT, "", "ValidateKey", "", "invalid UTF-8") from exc
    cleaned = key.lstrip("/")
    if not cleaned:
        raise new_error(INVALID_ARGUMENT, "", "ValidateKey", "", "empty key after slash normalization")
    for seg in cleaned.split("/"):
        if seg in (".", ".."):
            raise new_error(INVALID_ARGUMENT, "", "ValidateKey", "", "key contains . or .. path segment")
    full = posixpath.normpath(cleaned)
    norm_root = normalize_root(root)
    if not norm_root:
        return full
    root_clean = norm_root.rstrip("/")
    if full == root_clean or not full.startswith(root_clean + "/"):
        raise new_error(INVALID_ARGUMENT, "", "ValidateKey", "", "key escapes root prefix")
    return full[len(root_clean) + 1:]


def user_key(backend_path: str, root: str | None = None) -> str:
    norm_root = normalize_root(root)
    base = backend_path.lstrip("/")
    return (norm_root.rstrip("/") + "/" + base) if norm_root else base
