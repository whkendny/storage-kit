"""Exponential full-jitter retry (spec/errors.yaml §10.2)."""
from __future__ import annotations

import asyncio
import random
import time
from collections.abc import Callable

from .errors import CANCELLED, TIMEOUT, StorageError, code_of, normalize


def parse_retry_after(value: str) -> float:
    if not value:
        return 0.0
    try:
        return max(0.0, float(value))
    except ValueError:
        return 0.0


def do_retry(
    op: str,
    provider: str,
    key: str,
    max_attempts: int,
    base_delay: float,
    max_delay: float,
    idempotent: bool,
    reset: Callable[[], None] | None,
    fn: Callable[[int], object],
) -> tuple[int, object]:
    last_err: StorageError | None = None
    for attempt in range(1, max(1, max_attempts) + 1):
        try:
            if attempt > 1 and reset is not None:
                try:
                    reset()
                except Exception:
                    raise last_err from None
            return attempt, fn(attempt)
        except Exception as exc:
            if isinstance(exc, TimeoutError):
                last_err = normalize(exc, provider, op, key)
            else:
                last_err = normalize(exc, provider, op, key)
            if not idempotent or not last_err.temporary or attempt == max_attempts:
                raise last_err
            delay = random.uniform(0, min(max_delay, base_delay * (2 ** (attempt - 1))))
            if hasattr(exc, "retry_after"):
                delay = max(delay, parse_retry_after(getattr(exc, "retry_after", "")))
            time.sleep(delay)
    raise last_err


async def do_retry_async(
    op: str,
    provider: str,
    key: str,
    max_attempts: int,
    base_delay: float,
    max_delay: float,
    idempotent: bool,
    fn: Callable[[int], object],
) -> tuple[int, object]:
    last_err: StorageError | None = None
    for attempt in range(1, max(1, max_attempts) + 1):
        try:
            return attempt, await fn(attempt)
        except Exception as exc:
            last_err = normalize(exc, provider, op, key)
            if not idempotent or not last_err.temporary or attempt == max_attempts:
                raise last_err
            delay = random.uniform(0, min(max_delay, base_delay * (2 ** (attempt - 1))))
            await asyncio.sleep(delay)
    raise last_err
