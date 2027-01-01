"""storage-kit: unified cross-language object storage access."""
from __future__ import annotations

from .api import (
    AsyncStore, CORSRule, CORSAdmin, LifecycleAdmin, LifecycleRule, ListPage,
    ObjectInfo, Observer, OperationEvent, PresignedRequest, Store,
    open_async_store, open_store, register_driver,
)
from .capabilities import ALL_CAPABILITIES, Capabilities, declared_capabilities
from .config import ConfigFile, Credentials, StoreConfig, StoreOptions, load_config, load_file, parse_config, to_json
from .errors import StorageError, code_of, new_error, normalize

__version__ = "0.1.0"
__all__ = [
    "AsyncStore", "CORSRule", "CORSAdmin", "Capabilities", "ConfigFile", "Credentials",
    "LifecycleAdmin", "LifecycleRule", "ListPage", "ObjectInfo", "Observer",
    "OperationEvent", "PresignedRequest", "Store", "StoreConfig", "StoreOptions",
    "StorageError", "ALL_CAPABILITIES", "code_of", "declared_capabilities",
    "load_config", "load_file", "new_error", "normalize", "open_async_store",
    "open_store", "parse_config", "register_driver", "to_json",
]
