"""Run the 66-case shared YAML conformance suite against the Python fs backend."""
from __future__ import annotations

import json
import os
from datetime import datetime, timezone
from pathlib import Path

import yaml

from storagekit import open_store
from storagekit.adapters import opendal  # noqa: F401
from .cases import execute_case, fs_config, integration_config

SPEC_DIR = Path(__file__).resolve().parents[3] / "spec" / "conformance"


def load_cases() -> list[dict]:
    cases = []
    for path in sorted(SPEC_DIR.glob("*.yaml")):
        doc = yaml.safe_load(path.read_text(encoding="utf-8"))
        cases.extend(doc["cases"])
    assert len(cases) == 66, f"expected 66 cases, got {len(cases)}"
    return cases


def active_config():
    """Integration mode when SK_IT_ENDPOINT is set (real backend via Docker)."""
    if os.environ.get("SK_IT_ENDPOINT"):
        return integration_config()
    return fs_config()


def _cleanup_namespace(s, case_id: str) -> None:
    """Remove leftovers of a previous run under the case namespace (case-id prefix)."""
    try:
        for it in s.list(f"{case_id}/", recursive=True).items:
            try:
                s.delete(it.key)
            except Exception:
                pass
    except Exception:
        pass


def _cleanup_case_keys(s, case: dict) -> None:
    """Pre-clean every key referenced by steps + cleanup (Delete is idempotent)."""
    for step in (case.get("steps") or []) + (case.get("cleanup") or []):
        key = step.get("key") if isinstance(step, dict) else None
        if key:
            try:
                s.delete(key)
            except Exception:
                pass


def run_all(report_path: Path | None = None) -> dict:
    cases = load_cases()
    results = []
    failed = skipped = integration_only = passed = 0
    cfg = active_config()
    integration_mode = bool(os.environ.get("SK_IT_ENDPOINT"))
    s = open_store(cfg)
    caps = s.capabilities()
    try:
        for c in cases:
            if c["env"] == "integration" and not integration_mode:
                integration_only += 1
                results.append({"id": c["id"], "title": c["title"], "status": "integration_only",
                                "reason": "requires HTTP presign or real cloud credentials"})
                continue
            missing = [cap for cap in c["requires"] if not caps.supports(cap)]
            if missing:
                reason = "capability not supported: " + ",".join(missing)
                if c["core"]:
                    raise AssertionError(f"core case {c['id']} cannot skip: {reason}")
                skipped += 1
                results.append({"id": c["id"], "title": c["title"], "status": "skipped", "reason": reason})
                continue
            try:
                _cleanup_namespace(s, c["id"])
                _cleanup_case_keys(s, c)
                execute_case(c, s, caps)
                passed += 1
                results.append({"id": c["id"], "title": c["title"], "status": "passed"})
            except Exception as exc:
                failed += 1
                results.append({"id": c["id"], "title": c["title"], "status": "failed", "reason": str(exc)})
    finally:
        s.close()

    report = {
        "provider": cfg.provider, "language": "python", "total": len(cases),
        "passed": passed, "skipped": skipped, "integration_only": integration_only,
        "failed": failed, "generated_at": datetime.now(timezone.utc).isoformat(),
        "results": results,
    }
    out = report_path or Path(os.environ.get(
        "SK_CONFORMANCE_REPORT",
        Path(__file__).resolve().parents[2] / f"conformance-report-{cfg.provider}.json"))
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return report


def test_conformance_fs(tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    report = run_all()
    failures = [f"{r['id']}: {r.get('reason', '')}" for r in report["results"] if r["status"] == "failed"]
    assert not failures, "\n".join(failures)
