"""Minimal storage-kit example (Python, sync + async)."""
from __future__ import annotations

import asyncio
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "python" / "src"))

from storagekit import load_file, open_async_store, open_store  # noqa: E402
from storagekit.adapters import opendal  # noqa: E402,F401 - register driver
from storagekit.keys import normalize_root  # noqa: E402

CONFIG = Path(sys.argv[1]) if len(sys.argv) > 1 else Path(__file__).resolve().parent.parent / "config.yaml"


def main() -> None:
    cfg = load_file(CONFIG)
    with open_store(cfg.stores[cfg.default]) as store:
        prefix = normalize_root(cfg.stores[cfg.default].root)
        key = prefix + "examples/hello.txt"
        store.put(key, b"hello storage-kit")
        info = store.stat(key)
        print(f"stat: key={info.key} size={info.size} capabilities={len(store.capabilities().list())}")
        with store.get(key) as r:
            print(f"get: {r.read().decode()}")
        page = store.list(prefix + "examples/")
        for it in page.items:
            print(f"list: {it.key} ({it.size} bytes)")
        store.delete(key)
        print("deleted:", key)


async def async_main() -> None:
    cfg = load_file(CONFIG)
    store = open_async_store(cfg.stores[cfg.default])
    try:
        key = normalize_root(cfg.stores[cfg.default].root) + "examples/async-hello.txt"
        await store.aput(key, b"hello from async")
        with await store.aget(key) as r:
            print(f"async get: {r.read().decode()}")
        await store.adelete(key)
        print("async deleted:", key)
    finally:
        await store.aclose()


if __name__ == "__main__":
    main()
    asyncio.run(async_main())
