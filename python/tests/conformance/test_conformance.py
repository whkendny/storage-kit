"""Run the 66-case shared YAML conformance suite against the Python fs backend."""
from __future__ import annotations

import json
import os
from datetime import datetime, timezone
from pathlib import Path

import yaml

from storagekit import open_store
from storagekit.adapters import opendal  # noqa: F401
from .cases import execute_case, fs_config

SPEC_DIR = Path(__file__).resolve().parents[3] / "spec" / "conformance"


def load_cases() -> list[dict]:
    cases = []
    for path in sorted(SPEC_DIR.glob("*.yaml")):
        doc = yaml.safe_load(path.read_text(encoding="utf-8"))
        cases.extend(doc["cases"])
    assert len(cases) == 66, f"expected 66 cases, got {len(cases)}"
    return cases


def run_all(report_path: Path | None = None) -> dict:
    cases = load_cases()
    results = []
    failed = skipped = integration_only = passed = 0
    s = open_store(fs_config())
    caps = s.capabilities()
    try:
        for c in cases:
            if c["env"] == "integration":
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
                execute_case(c, s, caps)
                passed += 1
                results.append({"id": c["id"], "title": c["title"], "status": "passed"})
            except Exception as exc:
                failed += 1
                results.append({"id": c["id"], "title": c["title"], "status": "failed", "reason": str(exc)})
    finally:
        s.close()

    report = {
        "provider": "fs", "language": "python", "total": len(cases),
        "passed": passed, "skipped": skipped, "integration_only": integration_only,
        "failed": failed, "generated_at": datetime.now(timezone.utc).isoformat(),
        "results": results,
    }
    out = report_path or Path(os.environ.get("SK_CONFORMANCE_REPORT", Path(__file__).resolve().parents[2] / "conformance-report-fs.json"))
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return report


def test_conformance_fs(tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    report = run_all()
    failures = [f"{r['id']}: {r.get('reason', '')}" for r in report["results"] if r["status"] == "failed"]
    assert not failures, "\n".join(failures)
