"""Functional option values shared by sync and async Store implementations."""
from __future__ import annotations

from dataclasses import dataclass, field

from .capabilities import DEFAULT_CONCURRENCY, DEFAULT_PART_SIZE, DEFAULT_LIST_PAGE_MAX, MIN_PRESIGN_TTL_SECONDS
from .errors import INVALID_ARGUMENT, new_error


@dataclass
class PutOptions:
    content_type: str = ""
    metadata: dict[str, str] = field(default_factory=dict)
    if_not_exists: bool = False
    part_size: int = DEFAULT_PART_SIZE
    concurrency: int = DEFAULT_CONCURRENCY

    @classmethod
    def from_kwargs(cls, cfg, *, content_type=None, metadata=None, if_not_exists=False,
                    part_size=None, concurrency=None) -> "PutOptions":
        return cls(
            content_type=content_type or "",
            metadata=dict(metadata or {}),
            if_not_exists=bool(if_not_exists),
            part_size=part_size if part_size is not None else (cfg.options.part_size or DEFAULT_PART_SIZE),
            concurrency=concurrency if concurrency is not None else (cfg.options.concurrency or DEFAULT_CONCURRENCY),
        )


@dataclass
class GetOptions:
    offset: int = 0
    size: int = 0  # 0 means read to end

    @classmethod
    def from_kwargs(cls, *, offset: int = 0, size: int | None = None) -> "GetOptions":
        if offset < 0 or (size is not None and size < 0):
            raise new_error(INVALID_ARGUMENT, "", "Get", "", "negative offset or size")
        return cls(offset=offset, size=size or 0)


@dataclass
class ListOptions:
    recursive: bool = False
    page_size: int = DEFAULT_LIST_PAGE_MAX
    token: str = ""

    @classmethod
    def from_kwargs(cls, caps, *, recursive: bool = False, page_size: int | None = None,
                    token: str | None = None) -> "ListOptions":
        size = page_size if page_size is not None else DEFAULT_LIST_PAGE_MAX
        if size <= 0:
            raise new_error(INVALID_ARGUMENT, "", "List", "", "page_size must be positive")
        if caps.list_page_max > 0:
            size = min(size, caps.list_page_max)
        return cls(recursive=bool(recursive), page_size=size, token=token or "")


@dataclass
class CopyOptions:
    pass


def validate_presign_ttl(ttl: float, max_ttl: int) -> None:
    if ttl < MIN_PRESIGN_TTL_SECONDS or ttl > max_ttl:
        raise new_error(INVALID_ARGUMENT, "", "Presign", "", "ttl out of bounds")
